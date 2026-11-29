#!/usr/bin/env python3
"""Queue a ComfyUI video workflow and collect its output files.

Every command prints one JSON object on stdout. Failures print
{"error": "..."} and exit 1. Standard library only.
"""

import argparse
import http.client
import ipaddress
import json
import os
import random
import sys
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request

DEFAULT_SERVER = "http://127.0.0.1:8188"
DEFAULT_OUT = "comfyui-videos"
MANIFEST = ".comfyui-video.json"
REQUEST_TIMEOUT = 10
DOWNLOAD_TIMEOUT = 60

PROMPT = "{{prompt}}"
NUMBER_PLACEHOLDERS = ("{{seed}}", "{{width}}", "{{height}}")


class Failure(Exception):
    pass


def resolve_server(flag, env):
    raw = (flag or env.get("COMFYUI_URL") or DEFAULT_SERVER).strip()
    u = urllib.parse.urlsplit(raw)
    if u.scheme not in ("http", "https") or not u.netloc:
        raise Failure("ComfyUI address %r is not an http or https URL" % raw)
    return raw.rstrip("/")


def _loopback(host):
    if host == "localhost":
        return True
    try:
        return ipaddress.ip_address(host).is_loopback
    except ValueError:
        return False


class Client:
    def __init__(self, base):
        self.base = base
        host = urllib.parse.urlsplit(base).hostname or ""
        handlers = [urllib.request.ProxyHandler({})] if _loopback(host) else []
        self.opener = urllib.request.build_opener(*handlers)

    def _open(self, method, path, body, timeout):
        headers = {"Content-Type": "application/json"} if body is not None else {}
        req = urllib.request.Request(self.base + path, data=body, method=method, headers=headers)
        try:
            return self.opener.open(req, timeout=timeout)
        except urllib.error.HTTPError as e:
            return e
        except (urllib.error.URLError, OSError) as e:
            reason = getattr(e, "reason", e)
            raise Failure("ComfyUI at %s is not answering (%s); start ComfyUI there, "
                          "or pass --server / set COMFYUI_URL" % (self.base, reason))

    def request(self, method, path, body=None):
        resp = self._open(method, path, body, REQUEST_TIMEOUT)
        with resp:
            try:
                data = resp.read()
            except OSError as e:
                raise Failure("reading ComfyUI's reply to %s failed: %s" % (path, e))
            return resp.getcode(), data

    def get_json(self, path):
        status, data = self.request("GET", path)
        if status != 200:
            raise Failure("ComfyUI %s: HTTP %d: %s" % (path, status, clip(data.decode("utf-8", "replace"), 200)))
        try:
            return json.loads(data)
        except ValueError:
            raise Failure("ComfyUI %s did not answer with JSON" % path)

    def download(self, path, dest):
        resp = self._open("GET", path, None, DOWNLOAD_TIMEOUT)
        with resp:
            status = resp.getcode()
            if status != 200:
                raise Failure("downloading %s from ComfyUI: HTTP %d" % (os.path.basename(dest), status))
            expected = resp.headers.get("Content-Length")
            fd, tmp = tempfile.mkstemp(dir=os.path.dirname(dest), prefix=".part-")
            try:
                written = 0
                with os.fdopen(fd, "wb") as f:
                    while True:
                        chunk = resp.read(1 << 20)
                        if not chunk:
                            break
                        f.write(chunk)
                        written += len(chunk)
                if expected is not None and expected.isdigit() and written != int(expected):
                    raise Failure("downloading %s from ComfyUI was cut short (%d of %s bytes)"
                                  % (os.path.basename(dest), written, expected))
                os.replace(tmp, dest)
            except BaseException:
                if os.path.exists(tmp):
                    os.unlink(tmp)
                raise


def clip(s, n):
    return s if len(s) <= n else s[:n] + "…"


def load_workflow(path):
    try:
        with open(path, "rb") as f:
            graph = json.load(f)
    except OSError as e:
        raise Failure("read workflow: %s" % e)
    except ValueError as e:
        raise Failure("workflow %s is not JSON: %s" % (path, e))
    if not isinstance(graph, dict):
        raise Failure("workflow %s is not a ComfyUI API-format graph" % path)
    if isinstance(graph.get("prompt"), dict) and len(graph) <= 2:
        graph = graph["prompt"]
    return graph


def fill(value, numbers, prompt, found):
    if isinstance(value, dict):
        return {k: fill(v, numbers, prompt, found) for k, v in value.items()}
    if isinstance(value, list):
        return [fill(v, numbers, prompt, found) for v in value]
    if isinstance(value, str):
        if value in numbers:
            if numbers[value] is None:
                flag = "--" + value.strip("{}")
                raise Failure("the workflow uses %s; pass %s" % (value, flag))
            return numbers[value]
        if PROMPT in value:
            found.append(True)
            return value.replace(PROMPT, prompt)
    return value


def parse_set(item):
    target, sep, raw = item.partition("=")
    node, dot, name = target.partition(".")
    if not sep or not dot or not node or not name:
        raise Failure("--set %r is not NODE.INPUT=VALUE" % item)
    try:
        value = json.loads(raw)
    except ValueError:
        value = raw
    return node, name, value


def apply_sets(graph, items):
    for item in items:
        node, name, value = parse_set(item)
        entry = graph.get(node)
        if not isinstance(entry, dict) or not isinstance(entry.get("inputs"), dict):
            raise Failure("--set %s: the workflow has no node %r with inputs" % (item, node))
        entry["inputs"][name] = value


def build_graph(workflow, prompt, seed, width, height, sets):
    graph = load_workflow(workflow)
    numbers = {"{{seed}}": seed, "{{width}}": width, "{{height}}": height}
    found = []
    graph = fill(graph, numbers, prompt, found)
    if not found:
        raise Failure("workflow %s has no %s input" % (workflow, PROMPT))
    apply_sets(graph, sets)
    return graph


def refusal(status, data):
    try:
        reply = json.loads(data)
    except ValueError:
        reply = {}
    problems = []
    for node in (reply.get("node_errors") or {}).values():
        for e in node.get("errors") or []:
            detail = e.get("details") or ""
            cut = detail.find(" not in [")
            if cut >= 0:
                detail = detail[:cut] + " is not installed"
            problems.append(("%s: %s: %s" % (node.get("class_type", ""), e.get("message", ""), detail)).strip())
    problems.sort()
    if not problems:
        err = reply.get("error")
        if isinstance(err, dict) and err.get("message"):
            problems.append(err["message"])
        elif isinstance(err, str) and err:
            problems.append(err)
    if not problems:
        problems.append(clip(data.decode("utf-8", "replace").strip(), 300))
    return Failure("ComfyUI refused the workflow (HTTP %d): %s" % (status, "; ".join(problems)))


def cmd_submit(args):
    server = resolve_server(args.server, os.environ)
    seed = args.seed if args.seed is not None else random.randrange(1 << 50)
    graph = build_graph(args.workflow, args.prompt, seed, args.width, args.height, args.set)
    status, data = Client(server).request("POST", "/prompt", json.dumps({"prompt": graph}).encode())
    try:
        prompt_id = json.loads(data).get("prompt_id") if status == 200 else None
    except (ValueError, AttributeError):
        raise Failure("ComfyUI answered /prompt with something other than JSON")
    if not prompt_id:
        raise refusal(status, data)
    return {"id": prompt_id, "server": server, "seed": seed}


def execution_error(messages):
    for m in messages or []:
        if not isinstance(m, list) or len(m) != 2 or not isinstance(m[1], dict):
            continue
        if m[0] == "execution_error":
            text = ("%s: %s" % (m[1].get("node_type", ""), clip(str(m[1].get("exception_message", "")).strip(), 300)))
            return text.strip(": ") or "no error message"
        if m[0] == "execution_interrupted":
            return "the render was interrupted"
    return "no error message"


def output_refs(outputs):
    refs = []
    if not isinstance(outputs, dict):
        return refs
    for node in sorted(outputs):
        node_outputs = outputs[node]
        if not isinstance(node_outputs, dict):
            continue
        for items in node_outputs.values():
            if not isinstance(items, list):
                continue
            for item in items:
                if isinstance(item, dict) and isinstance(item.get("filename"), str):
                    refs.append(item)
    return refs


def check_id(prompt_id):
    if prompt_id in ("", ".", "..") or "/" in prompt_id or "\\" in prompt_id:
        raise Failure("id %r is not a ComfyUI prompt id" % prompt_id)
    return prompt_id


def local_name(filename):
    name = os.path.basename(filename.replace("\\", "/")).lstrip(".")
    if not name:
        raise Failure("ComfyUI reported an output file with no usable name: %r" % filename)
    return name


def local_names(refs):
    names, seen = [], set()
    for ref in refs:
        name = local_name(ref["filename"])
        stem, ext = os.path.splitext(name)
        n = 2
        while name in seen:
            name = "%s-%d%s" % (stem, n, ext)
            n += 1
        seen.add(name)
        names.append(name)
    return names


def read_manifest(folder):
    try:
        with open(os.path.join(folder, MANIFEST)) as f:
            files = json.load(f)["files"]
    except (OSError, ValueError, KeyError, TypeError):
        return None
    paths = [os.path.join(folder, n) for n in files if isinstance(n, str)]
    if paths and all(os.path.isfile(p) for p in paths):
        return paths
    return None


def collect(client, entry, folder):
    refs = output_refs(entry.get("outputs"))
    if not refs:
        return None
    os.makedirs(folder, exist_ok=True)
    names = local_names(refs)
    for ref, name in zip(refs, names):
        dest = os.path.join(folder, name)
        if os.path.isfile(dest):
            continue
        q = urllib.parse.urlencode({"filename": ref["filename"], "subfolder": ref.get("subfolder", ""),
                                    "type": ref.get("type", "output")})
        client.download("/view?" + q, dest)
    with open(os.path.join(folder, MANIFEST), "w") as f:
        json.dump({"files": names}, f)
    return [os.path.join(folder, n) for n in names]


def queued(client, prompt_id):
    queue = client.get_json("/queue")
    if not isinstance(queue, dict):
        raise Failure("ComfyUI /queue did not answer with a queue")
    for key in ("queue_running", "queue_pending"):
        for item in queue.get(key) or []:
            if isinstance(item, list) and len(item) > 1 and item[1] == prompt_id:
                return True
    return False


def cmd_wait(args):
    prompt_id = check_id(args.id)
    folder = os.path.abspath(os.path.join(args.out, prompt_id))
    done = read_manifest(folder)
    if done:
        return {"state": "done", "id": prompt_id, "files": done}
    client = Client(resolve_server(args.server, os.environ))
    deadline = time.monotonic() + max(args.max_seconds, 0)
    missing = 0
    while True:
        history = client.get_json("/history/" + urllib.parse.quote(prompt_id, safe=""))
        entry = history.get(prompt_id) if isinstance(history, dict) else None
        if isinstance(entry, dict):
            missing = 0
            status = entry.get("status") or {}
            if status.get("status_str") == "error":
                return {"state": "failed", "id": prompt_id, "error": execution_error(status.get("messages"))}
            if status.get("completed"):
                files = collect(client, entry, folder)
                if files is None:
                    return {"state": "failed", "id": prompt_id,
                            "error": "the workflow finished without producing any output file"}
                return {"state": "done", "id": prompt_id, "files": files}
        elif queued(client, prompt_id):
            missing = 0
        else:
            missing += 1
            if missing == 2:
                return {"state": "gone", "id": prompt_id}
            time.sleep(args.poll)
            continue
        if time.monotonic() + args.poll > deadline:
            return {"state": "running", "id": prompt_id}
        time.sleep(args.poll)


class JSONArgumentParser(argparse.ArgumentParser):
    def error(self, message):
        print(json.dumps({"error": message}))
        sys.exit(2)


def parser():
    p = JSONArgumentParser(description=__doc__.splitlines()[0])
    sub = p.add_subparsers(dest="command", required=True)

    s = sub.add_parser("submit", help="queue a workflow and print its id")
    s.add_argument("--workflow", required=True, help="workflow file in ComfyUI API format")
    s.add_argument("--prompt", required=True, help="text for the {{prompt}} placeholder")
    s.add_argument("--server", help="ComfyUI URL (default: $COMFYUI_URL, then %s)" % DEFAULT_SERVER)
    s.add_argument("--seed", type=int, help="value for {{seed}} (default: random)")
    s.add_argument("--width", type=int, help="value for {{width}}")
    s.add_argument("--height", type=int, help="value for {{height}}")
    s.add_argument("--set", action="append", default=[], metavar="NODE.INPUT=VALUE",
                   help="override one node input; VALUE is read as JSON, else as text")

    w = sub.add_parser("wait", help="wait for a queued workflow and download its outputs")
    w.add_argument("--id", required=True, help="id printed by submit")
    w.add_argument("--server", help="ComfyUI URL (default: $COMFYUI_URL, then %s)" % DEFAULT_SERVER)
    w.add_argument("--out", default=DEFAULT_OUT, help="download folder (default: ./%s)" % DEFAULT_OUT)
    w.add_argument("--max-seconds", type=float, default=25, help="return 'running' after this long (default: 25)")
    w.add_argument("--poll", type=float, default=1.0, help=argparse.SUPPRESS)
    return p


def main(argv=None):
    args = parser().parse_args(argv)
    try:
        result = cmd_submit(args) if args.command == "submit" else cmd_wait(args)
    except (Failure, OSError, http.client.HTTPException) as e:
        print(json.dumps({"error": str(e)}))
        return 1
    print(json.dumps(result))
    return 0


if __name__ == "__main__":
    sys.exit(main())
