//! Adding a device by comparing six digits, at both ends.
use super::VoiceApp;
use crate::devices::{Asked, HostStatus, Nearby, Refused};
use crate::model::{HostChange, Purpose, Screen, string};
use serde_json::{Value, json};
use std::time::{Duration, Instant};

/// How long a request has been shown before a click answers it: one that was
/// meant for something else must not.
const ANSWER_AFTER: Duration = Duration::from_secs(1);

impl VoiceApp {
    pub(super) fn host_told(&mut self, data: &Value) {
        let Ok(status) = serde_json::from_value::<HostStatus>(data.clone()) else {
            return;
        };
        let hosting = &mut self.hosting;
        let id = |s: &Option<HostStatus>| {
            let request = s.as_ref()?.request.as_ref()?;
            Some((request.id.clone(), request.name.clone()))
        };
        let before = id(&hosting.status);
        let now = status.request.as_ref().map(|r| r.id.clone());
        if now != before.as_ref().map(|(id, _)| id.clone()) {
            if now.is_some() {
                hosting.asked_at = Some(Instant::now());
                hosting.notice.clear();
            } else if let Some((id, name)) = before
                && hosting.answered.as_ref() != Some(&id)
            {
                hosting.notice = format!("{name} no longer asks.");
            }
        }
        // Where devices cannot find this computer, a code is the way to add
        // the first.
        let code = self.screen == Screen::Host
            && status.on
            && !status.nearby
            && status.devices.is_empty()
            && status.code.is_none()
            && !hosting.adding;
        hosting.status = Some(status);
        if code {
            self.host_code(false);
        }
    }

    /// Has the engine watch what the screen that is there shows. Not every way
    /// to a screen goes through navigate, so this is also done for each frame.
    pub(super) fn follow_screen(&mut self) {
        if self.connected && self.others.watched != Some(self.screen) {
            let from = self.others.watched.replace(self.screen);
            self.watch_devices(from.unwrap_or(Screen::Setup), self.screen);
        }
    }

    /// Requests are taken while the screen that shows them is on view.
    pub(super) fn attend(&mut self) {
        self.follow_screen();
        let here = self.connected && self.screen == Screen::Host && !self.resident.hidden;
        if here != self.hosting.attending {
            self.hosting.attending = here;
            self.request("host_attend", json!({"enabled": here}), Purpose::Ignore);
        }
    }

    pub fn can_answer(&self) -> bool {
        self.hosting
            .asked_at
            .is_some_and(|at| at.elapsed() >= ANSWER_AFTER)
    }
    pub fn host_answer(&mut self, id: &str, name: &str, allow: bool) {
        self.hosting.answered = Some(id.to_owned());
        self.request(
            "host_answer",
            json!({"request": id, "enabled": allow}),
            Purpose::Host(HostChange::Said(if allow {
                format!("{name} is allowed, and goes on by itself.")
            } else {
                format!("{name} was not allowed.")
            })),
        );
    }
    pub fn host_disconnect(&mut self, id: &str, name: &str) {
        self.request(
            "host_disconnect",
            json!({"device_id": id}),
            Purpose::Host(HostChange::Said(format!(
                "{name} is disconnected. It is still allowed, and can connect again."
            ))),
        );
    }

    /// The computers nearby that can be added.
    pub fn nearby(&self) -> Vec<Nearby> {
        let known = |n: &Nearby| {
            let list = self.others.list.as_ref()?;
            let one = list.computers.iter().find(|k| k.computer.id == n.id)?;
            Some(one.state != "unpaired")
        };
        let found = self.others.nearby.iter().flat_map(|s| &s.found);
        found
            .filter(|n| !known(n).unwrap_or(n.known))
            .cloned()
            .collect()
    }
    pub fn ask_computer(&mut self, computer: &Nearby) {
        self.others.pair_error.clear();
        self.others.notice = None;
        self.others.asked = None;
        let id = self.request(
            "computer_ask",
            json!({"computer_id": computer.id, "text": self.others.device_name}),
            Purpose::Ask,
        );
        self.others.asking = Some((id, computer.name.clone()));
    }
    pub(super) fn asked(&mut self, data: &Value) {
        if let Ok(asked) = serde_json::from_value::<Asked>(data.clone())
            && self
                .others
                .asking
                .as_ref()
                .is_some_and(|(id, _)| *id == asked.request)
        {
            self.others.asked = Some(asked);
        }
    }
    pub(super) fn ask_result(&mut self, id: u64, result: Result<Value, String>) {
        if self
            .others
            .asking
            .as_ref()
            .is_none_or(|(now, _)| *now != id)
        {
            return;
        }
        self.others.asking = None;
        self.others.asked = None;
        match result {
            Ok(v) => match serde_json::from_value::<Refused>(v["refused"].clone()) {
                Ok(why) => {
                    self.others.by_code |= matches!(why.kind.as_str(), "older" | "tampered");
                    self.others.notice = Some((why.message, true));
                }
                Err(_) => {
                    self.others.notice =
                        Some((format!("{} allows this device", string(&v, "name")), false));
                }
            },
            Err(error) if error == "Cancelled" => {}
            Err(error) => self.others.notice = Some((error, true)),
        }
    }
}
