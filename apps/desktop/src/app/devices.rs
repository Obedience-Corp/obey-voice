//! Letting devices into this computer, and using another one from here.
use super::VoiceApp;
use crate::devices::{Away, Computer, KnownList};
use crate::model::{HostChange, Purpose, Screen, State, string};
use eframe::egui;
use serde_json::{Value, json};
use std::time::Instant;

impl VoiceApp {
    /// The engine looks at these only for as long as a screen shows them.
    pub(super) fn watch_devices(&mut self, from: Screen, to: Screen) {
        for (screen, method) in [
            (Screen::Host, "host_watch"),
            (Screen::Computers, "computers_watch"),
        ] {
            if (from == screen) != (to == screen) {
                self.request(method, json!({"enabled": to == screen}), Purpose::Ignore);
            }
        }
        if to == Screen::Host {
            self.hosting.asking = None;
            self.hosting.notice.clear();
        }
    }

    pub fn host_turn(&mut self, on: bool, port: Option<u16>) {
        self.hosting.turning = Some(on);
        self.hosting.asking = None;
        self.hosting.port_in_use = None;
        self.hosting.notice.clear();
        self.request(
            if on { "host_on" } else { "host_off" },
            json!({"port": port.unwrap_or(0)}),
            Purpose::Host(HostChange::Turn(on)),
        );
    }
    /// `fresh` replaces a code that still works.
    pub fn host_code(&mut self, fresh: bool) {
        self.hosting.adding = true;
        self.request(
            "host_code",
            json!({"enabled": fresh}),
            Purpose::Host(HostChange::Code),
        );
    }
    pub fn host_device(&mut self, method: &str, id: &str, enabled: bool) {
        self.hosting.asking = None;
        self.request(
            method,
            json!({"device_id": id, "enabled": enabled}),
            Purpose::Host(HostChange::Device),
        );
    }

    pub fn pair(&mut self) {
        self.others.pair_error.clear();
        self.others.notice = None;
        let id = self.request(
            "computer_pair",
            json!({"address": self.others.address, "code": self.others.code, "text": self.others.device_name}),
            Purpose::Pair,
        );
        self.others.pairing = Some(id);
    }
    pub fn cancel_request(&mut self, id: u64) {
        self.request("cancel", json!({"target": id}), Purpose::Ignore);
    }

    /// Opens a conversation on another computer in the chat screen: a new one,
    /// the one left open there (`left`), or a saved one.
    pub fn begin_away(&mut self, computer: Computer, left: &str, saved: &str, typed: bool) {
        if self.active || self.starting {
            return;
        }
        self.others.notice = None;
        self.navigate(Screen::Chat);
        self.starting = true;
        self.error = None;
        self.state = State::default();
        self.status = format!("Opening the conversation on {}…", computer.name);
        let request = self.request(
            "away_start",
            json!({"computer_id": computer.id, "conversation": left, "resume": saved, "text_only": typed}),
            Purpose::Start,
        );
        self.away = Some(Away {
            computer,
            request,
            sound: !typed,
            ..Default::default()
        });
    }
    pub fn cancel_away(&mut self) {
        if let Some(away) = &mut self.away {
            away.cancelled = true;
            let id = away.request;
            self.cancel_request(id);
        }
    }
    pub fn end_away(&mut self) {
        if let Some(away) = &mut self.away {
            away.ending = true;
            self.request("away_end", json!({}), Purpose::EndAway);
        }
    }
    pub fn load_away_personas(&mut self) {
        if self.away.is_some() && self.active {
            self.request("away_personas", json!({}), Purpose::AwayPersonas);
        }
    }
    pub fn away_name(&self) -> Option<&str> {
        self.away.as_ref().map(|away| away.computer.name.as_str())
    }
    /// Whether what is done in the chat screen reaches the conversation.
    pub fn reachable(&self) -> bool {
        self.away
            .as_ref()
            .is_none_or(|away| away.reconnecting.is_none() && !away.ending && self.active)
    }

    /// A conversation elsewhere is not listened to while a screen about
    /// something else is open, as one here is not.
    pub(super) fn pause_away(&mut self) {
        if !self.active || !self.reachable() {
            return;
        }
        let Some(away) = &mut self.away else { return };
        let listen = if self.screen.manager() && !away.mic_paused && self.state.mic {
            false
        } else if self.screen == Screen::Chat && away.mic_paused {
            true
        } else {
            return;
        };
        away.mic_paused = !listen;
        self.action("mic", "", listen);
    }

    pub(super) fn device_result(&mut self, purpose: Purpose, result: Result<Value, String>) {
        match purpose {
            Purpose::Host(HostChange::Turn(on)) => {
                self.hosting.turning = None;
                match result {
                    Ok(v) => {
                        self.hosting.port_in_use =
                            serde_json::from_value(v["port_in_use"].clone()).ok();
                        if self.hosting.port_in_use.is_some() {
                            return;
                        }
                        self.hosting.notice = match v["ended"].as_u64() {
                            Some(1) => "One conversation was ended and saved.".into(),
                            Some(n @ 2..) => format!("{n} conversations were ended and saved."),
                            _ => String::new(),
                        };
                        // The next thing to do is adding the first device.
                        let none = |s: &crate::devices::HostStatus| s.devices.is_empty();
                        if on && self.hosting.status.as_ref().is_some_and(none) {
                            self.host_code(false);
                        }
                    }
                    Err(error) => self.error = Some(error),
                }
            }
            Purpose::Host(_) => {
                if let Err(error) = result {
                    self.error = Some(error);
                }
            }
            Purpose::Pair => {
                self.others.pairing = None;
                match result {
                    Ok(computer) => {
                        self.others.address.clear();
                        self.others.code.clear();
                        self.status = format!("Paired with {}", string(&computer, "name"));
                    }
                    Err(error) if error == "Cancelled" => {}
                    Err(error) => self.others.pair_error = error,
                }
            }
            Purpose::AwayPersonas => {
                if let (Some(away), Ok(v)) = (&mut self.away, result) {
                    away.personas = serde_json::from_value(v).unwrap_or_default();
                }
            }
            Purpose::EndAway => {
                if let Err(error) = result {
                    if let Some(away) = &mut self.away {
                        away.ending = false;
                    }
                    self.error = Some(error);
                }
            }
            _ => {}
        }
    }
    /// A conversation elsewhere that did not open.
    pub(super) fn away_not_opened(&mut self, error: String) {
        let Some(away) = self.away.take() else { return };
        self.starting = false;
        self.active = false;
        self.status = "Ready".into();
        if !away.cancelled {
            self.others.notice = Some((error, true));
        }
        self.navigate(Screen::Computers);
    }

    pub(super) fn device_event(&mut self, event: &str, data: &Value) {
        match event {
            "host" => self.hosting.status = serde_json::from_value(data.clone()).ok(),
            "computers" => {
                let list: KnownList = serde_json::from_value(data.clone()).unwrap_or_default();
                if self.others.list.is_none() {
                    self.others.device_name.clone_from(&list.device_name);
                }
                self.others.list = Some(list);
            }
            "away" => {
                let Some(away) = &mut self.away else { return };
                let reconnecting = data["reconnecting"] == true;
                if !reconnecting && let Some(since) = away.reconnecting.take() {
                    self.status = format!(
                        "Connected to {} again after {} s",
                        away.computer.name,
                        since.elapsed().as_secs().max(1)
                    );
                } else if reconnecting && away.reconnecting.is_none() {
                    away.reconnecting = Some(Instant::now());
                    self.talk_held = false;
                }
            }
            "away_sound" => {
                if let Some(away) = &mut self.away {
                    away.sound_problem = data.as_str().unwrap_or_default().into();
                }
            }
            "away_unsent" => {
                let text = data.as_str().unwrap_or_default();
                if !self.composer.contains(text) {
                    self.composer = format!("{text}\n{}", self.composer).trim().into();
                }
                self.error = Some(
                    "The connection was lost as you sent this message, and it is not in the conversation. It is back in the text field."
                        .into(),
                );
            }
            "away_copy" => {
                self.copied = data.as_str().map(str::to_owned);
            }
            "away_closed" => self.away_closed(data),
            _ => {}
        }
    }
    fn away_closed(&mut self, data: &Value) {
        let Some(away) = self.away.take() else { return };
        let name = &away.computer.name;
        let left = data["how"] == "left";
        let message = if left {
            format!(
                "Your conversation is still open on {name}. It waits ten minutes for you, and is then saved."
            )
        } else {
            string(data, "message")
        };
        self.others.notice = Some((message.clone(), data["how"] == "refused"));
        self.active = false;
        self.starting = false;
        self.talk_held = false;
        self.state = State::default();
        self.status = if left {
            format!("Left open on {name}")
        } else {
            "Ready".into()
        };
        // Leaving for another screen has gone there already.
        match self.screen {
            Screen::Chat | Screen::Personas | Screen::Workers => self.navigate(Screen::Computers),
            _ if !left => self.status = message,
            _ => {}
        }
    }
    pub(super) fn device_logic(&mut self, ctx: &egui::Context) {
        if let Some(text) = self.copied.take() {
            ctx.copy_text(text);
        }
        self.pause_away();
    }
}
