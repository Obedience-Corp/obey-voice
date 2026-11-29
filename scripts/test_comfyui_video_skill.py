"""skills/comfyui-video against a fake ComfyUI on an ephemeral localhost port."""

import importlib.util
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import socket
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import urllib.parse

SCRIPT = Path(__file__).resolve().parent.parent / "skills" / "comfyui-video" / "comfyui_video.py"


class FakeComfyUI:
    def __init__(self):
        self.requests = []
        self.posted = []
        self.prompt_reply = (200, {"prompt_id": "job-1", "number": 1, "node_errors": {}})
        self.history = {}
        self.queue = {"queue_running": [], "queue_pending": []}
        self.files = {}
        self.truncate = set()
        fake = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def reply(self, status, body, ctype="application/json"):
                data = json.dumps(body).encode() if ctype == "application/json" else body
                self.send_response(status)
                self.send_header("Content-Type", ctype)
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def do_POST(self):
                fake.requests.append(("POST", self.path))
                body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
                if self.path == "/prompt":
                    fake.posted.append(json.loads(body))
                    self.reply(*fake.prompt_reply)
                else:
                    self.reply(404, {})

            def do_GET(self):
                fake.requests.append(("GET", self.path))
                url = urllib.parse.urlsplit(self.path)
                if url.path.startswith("/history/"):
                    pid = urllib.parse.unquote(url.path[len("/history/"):])
                    self.reply(200, {pid: fake.history[pid]} if pid in fake.history else {})
                elif url.path == "/queue":
                    self.reply(200, fake.queue)
                elif url.path == "/view":
                    q = urllib.parse.parse_qs(url.query)
                    key = (q["filename"][0], q.get("subfolder", [""])[0], q["type"][0])
                    if key in fake.truncate:
                        self.send_response(200)
                        self.send_header("Content-Length", str(len(fake.files[key]) + 100))
                        self.end_headers()
                        self.wfile.write(fake.files[key])
                        self.close_connection = True
                    elif key in fake.files:
                        self.reply(200, fake.files[key], "application/octet-stream")
                    else:
                        self.reply(404, {})
                else:
                    self.reply(404, {})

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.url = "http://127.0.0.1:%d" % self.server.server_address[1]
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    def close(self):
        self.server.shutdown()
        self.server.server_close()

    def hits(self, method, prefix):
        return [p for m, p in self.requests if m == method and p.startswith(prefix)]


def done_entry(outputs):
    return {"status": {"status_str": "success", "completed": True, "messages": []}, "outputs": outputs}


class ComfyUIVideoSkillTest(unittest.TestCase):
    def setUp(self):
        self.fake = FakeComfyUI()
        self.addCleanup(self.fake.close)
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.dir = Path(temp.name).resolve()
        self.env = {k: v for k, v in os.environ.items()
                    if k.upper() not in ("COMFYUI_URL", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY")}
        self.env["COMFYUI_URL"] = self.fake.url
        self.addCleanup(self.assert_server_untouched)

    def run_script(self, *args):
        proc = subprocess.run([sys.executable, "-I", "-B", str(SCRIPT), *args, "--server", self.fake.url],
                              cwd=self.dir, env=self.env, capture_output=True, text=True, timeout=60)
        return proc.returncode, json.loads(proc.stdout)

    def workflow(self, graph):
        path = self.dir / "workflow.json"
        path.write_text(json.dumps(graph))
        return str(path)

    def assert_server_untouched(self):
        for method, path in self.fake.requests:
            self.assertFalse(path.startswith(("/interrupt", "/free")), path)
            if method == "POST":
                self.assertEqual(path, "/prompt")

    def test_submit_fills_placeholders_and_posts_prompt(self):
        wf = self.workflow({
            "3": {"class_type": "Sampler", "inputs": {"seed": "{{seed}}", "steps": 20}},
            "5": {"class_type": "Latent", "inputs": {"width": "{{width}}", "height": "{{height}}", "length": 33}},
            "6": {"class_type": "Text", "inputs": {"text": "a {{prompt}}, slow pan", "note": "{{seed}} frames"}},
        })
        code, out = self.run_script("submit", "--workflow", wf, "--prompt", "fox in snow", "--seed", "7",
                                    "--width", "640", "--height", "360",
                                    "--set", "5.length=49", "--set", "6.label=clip one")
        self.assertEqual(code, 0, out)
        self.assertEqual(out["id"], "job-1")
        self.assertEqual(out["server"], self.fake.url)
        graph = self.fake.posted[0]["prompt"]
        self.assertEqual(graph["3"]["inputs"]["seed"], 7)
        self.assertEqual(graph["5"]["inputs"], {"width": 640, "height": 360, "length": 49})
        self.assertEqual(graph["6"]["inputs"]["text"], "a fox in snow, slow pan")
        self.assertEqual(graph["6"]["inputs"]["note"], "{{seed}} frames")
        self.assertEqual(graph["6"]["inputs"]["label"], "clip one")

    def test_submit_unwraps_saved_prompt_and_picks_a_seed(self):
        wf = self.workflow({"prompt": {"1": {"inputs": {"text": "{{prompt}}", "seed": "{{seed}}"}}}})
        code, out = self.run_script("submit", "--workflow", wf, "--prompt", "rain")
        self.assertEqual(code, 0, out)
        inputs = self.fake.posted[0]["prompt"]["1"]["inputs"]
        self.assertEqual(inputs["text"], "rain")
        self.assertIsInstance(inputs["seed"], int)
        self.assertEqual(inputs["seed"], out["seed"])

    def test_submit_without_prompt_placeholder_fails_before_posting(self):
        wf = self.workflow({"1": {"inputs": {"text": "fixed text"}}})
        code, out = self.run_script("submit", "--workflow", wf, "--prompt", "rain")
        self.assertEqual(code, 1)
        self.assertIn("{{prompt}}", out["error"])
        self.assertEqual(self.fake.requests, [])

    def test_submit_requires_size_the_workflow_uses(self):
        wf = self.workflow({"1": {"inputs": {"text": "{{prompt}}", "width": "{{width}}"}}})
        code, out = self.run_script("submit", "--workflow", wf, "--prompt", "rain")
        self.assertEqual(code, 1)
        self.assertIn("--width", out["error"])
        self.assertEqual(self.fake.requests, [])

    def test_submit_set_on_unknown_node_fails(self):
        wf = self.workflow({"1": {"inputs": {"text": "{{prompt}}"}}})
        code, out = self.run_script("submit", "--workflow", wf, "--prompt", "rain", "--set", "9.fps=24")
        self.assertEqual(code, 1)
        self.assertIn("'9'", out["error"])
        self.assertEqual(self.fake.requests, [])

    def test_submit_reports_refusal_without_installed_file_list(self):
        self.fake.prompt_reply = (400, {"error": {"message": "Prompt outputs failed validation"}, "node_errors": {
            "4": {"class_type": "UNETLoader", "errors": [{
                "message": "Value not in list",
                "details": "unet_name: 'video.safetensors' not in ['a.safetensors', 'b.safetensors']"}]}}})
        wf = self.workflow({"1": {"inputs": {"text": "{{prompt}}"}}})
        code, out = self.run_script("submit", "--workflow", wf, "--prompt", "rain")
        self.assertEqual(code, 1)
        self.assertIn("unet_name: 'video.safetensors' is not installed", out["error"])
        self.assertNotIn("a.safetensors", out["error"])

    def test_wait_running_returns_by_max_seconds(self):
        self.fake.queue["queue_running"] = [[1, "job-1", {}, {}, []]]
        start = time.monotonic()
        code, out = self.run_script("wait", "--id", "job-1", "--max-seconds", "0.5", "--poll", "0.05")
        self.assertLess(time.monotonic() - start, 10)
        self.assertEqual(code, 0, out)
        self.assertEqual(out, {"state": "running", "id": "job-1"})
        self.assertGreater(len(self.fake.hits("GET", "/history/job-1")), 1)

    def test_wait_done_downloads_to_reported_path_and_rewait_downloads_nothing(self):
        self.fake.history["job-1"] = done_entry({
            "12": {"gifs": [{"filename": "clip_00001.mp4", "subfolder": "video", "type": "output"}]},
            "13": {"images": [{"filename": "clip_00001.png", "subfolder": "", "type": "temp"}],
                   "animated": [True]},
        })
        self.fake.files[("clip_00001.mp4", "video", "output")] = b"mp4 bytes"
        self.fake.files[("clip_00001.png", "", "temp")] = b"png bytes"
        code, out = self.run_script("wait", "--id", "job-1", "--out", "renders", "--poll", "0.05")
        self.assertEqual(code, 0, out)
        self.assertEqual(out["state"], "done")
        expected = [str(self.dir / "renders" / "job-1" / "clip_00001.mp4"),
                    str(self.dir / "renders" / "job-1" / "clip_00001.png")]
        self.assertEqual(out["files"], expected)
        for path in out["files"]:
            self.assertTrue(os.path.isabs(path))
        self.assertEqual(Path(expected[0]).read_bytes(), b"mp4 bytes")
        self.assertEqual(Path(expected[1]).read_bytes(), b"png bytes")
        self.assertEqual(len(self.fake.hits("GET", "/view")), 2)

        code, again = self.run_script("wait", "--id", "job-1", "--out", "renders")
        self.assertEqual((code, again), (0, out))
        (self.dir / "renders" / "job-1" / ".comfyui-video.json").unlink()
        code, again = self.run_script("wait", "--id", "job-1", "--out", "renders")
        self.assertEqual((code, again), (0, out))
        self.assertEqual(len(self.fake.hits("GET", "/view")), 2)

    def test_wait_cut_short_download_is_an_error_and_leaves_nothing(self):
        self.fake.history["job-1"] = done_entry({"9": {"gifs": [{"filename": "v.mp4", "type": "output"}]}})
        self.fake.files[("v.mp4", "", "output")] = b"partial"
        self.fake.truncate.add(("v.mp4", "", "output"))
        code, out = self.run_script("wait", "--id", "job-1")
        self.assertEqual(code, 1, out)
        self.assertIn("v.mp4", out["error"])
        self.assertEqual(list((self.dir / "comfyui-videos" / "job-1").iterdir()), [])

    def test_wait_default_out_is_under_working_directory(self):
        self.fake.history["job-1"] = done_entry({"9": {"videos": [{"filename": "v.webm", "type": "output"}]}})
        self.fake.files[("v.webm", "", "output")] = b"webm"
        code, out = self.run_script("wait", "--id", "job-1")
        self.assertEqual(code, 0, out)
        self.assertEqual(out["files"], [str(self.dir / "comfyui-videos" / "job-1" / "v.webm")])

    def test_wait_failed_carries_comfyui_error(self):
        self.fake.history["job-1"] = {"status": {"status_str": "error", "completed": False, "messages": [
            ["execution_start", {"prompt_id": "job-1"}],
            ["execution_error", {"prompt_id": "job-1", "node_type": "VAEDecode",
                                 "exception_message": "out of memory\n"}]]}, "outputs": {}}
        code, out = self.run_script("wait", "--id", "job-1")
        self.assertEqual(code, 0, out)
        self.assertEqual(out, {"state": "failed", "id": "job-1", "error": "VAEDecode: out of memory"})

    def test_wait_completed_without_outputs_is_failed(self):
        self.fake.history["job-1"] = done_entry({})
        code, out = self.run_script("wait", "--id", "job-1")
        self.assertEqual(code, 0, out)
        self.assertEqual(out["state"], "failed")

    def test_wait_gone_when_in_neither_history_nor_queue(self):
        code, out = self.run_script("wait", "--id", "job-1", "--poll", "0.05")
        self.assertEqual(code, 0, out)
        self.assertEqual(out, {"state": "gone", "id": "job-1"})
        self.assertEqual(len(self.fake.hits("GET", "/queue")), 2)

    def test_wait_rejects_id_that_is_a_path(self):
        code, out = self.run_script("wait", "--id", "../x")
        self.assertEqual(code, 1)
        self.assertEqual(self.fake.requests, [])

    def test_unreachable_server_is_an_error(self):
        sock = socket.socket()
        sock.bind(("127.0.0.1", 0))
        closed = "http://127.0.0.1:%d" % sock.getsockname()[1]
        sock.close()
        proc = subprocess.run([sys.executable, "-I", "-B", str(SCRIPT), "wait", "--id", "job-1", "--server", closed],
                              cwd=self.dir, env=self.env, capture_output=True, text=True, timeout=60)
        self.assertEqual(proc.returncode, 1)
        self.assertIn("not answering", json.loads(proc.stdout)["error"])

    def test_server_order_is_flag_then_env_then_default(self):
        spec = importlib.util.spec_from_file_location("comfyui_video", SCRIPT)
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        self.assertEqual(mod.resolve_server("http://a:1/", {"COMFYUI_URL": "http://b:2"}), "http://a:1")
        self.assertEqual(mod.resolve_server(None, {"COMFYUI_URL": "http://b:2"}), "http://b:2")
        self.assertEqual(mod.resolve_server(None, {}), "http://127.0.0.1:8188")
        with self.assertRaises(mod.Failure):
            mod.resolve_server("b:2", {})


if __name__ == "__main__":
    unittest.main()
