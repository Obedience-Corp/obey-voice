//! "Use on another device": this computer, as the one other devices use.
use super::adding::MEANS;
use super::{card, danger, good, one_line, say, sentence};
use crate::app::VoiceApp;
use crate::devices::{Asking, Device, HostStatus, ago, now};
use crate::model::Screen;
use crate::theme::{accent, muted, selected};
use eframe::egui::{self, RichText};
use std::time::Duration;

impl VoiceApp {
    pub(super) fn host_screen(&mut self, ui: &mut egui::Ui) {
        egui::ScrollArea::vertical()
            .id_salt("host")
            .auto_shrink([false, false])
            .show(ui, |ui| {
                let Some(status) = self.hosting.status.clone() else {
                    ui.spinner();
                    return;
                };
                if status.on {
                    // The address and the time a code has left are read here.
                    ui.ctx().request_repaint_after(Duration::from_secs(1));
                }
                if let Some(request) = &status.request {
                    card(ui, |ui| self.host_request(ui, request));
                    ui.add_space(12.);
                }
                card(ui, |ui| self.host_switch(ui, &status));
                let waiting = status.devices.iter().any(|d| !d.allowed);
                let list = status.supported && (status.on || !status.devices.is_empty());
                // One that waits for an answer comes before adding another.
                for devices in [waiting, !waiting] {
                    if devices && list {
                        ui.add_space(12.);
                        card(ui, |ui| self.host_devices(ui, &status));
                    } else if !devices && status.on {
                        ui.add_space(12.);
                        card(ui, |ui| self.host_add(ui, &status));
                    }
                }
                ui.add_space(12.);
                card(ui, |ui| {
                    ui.strong("Phones and browsers without Obey Voice");
                    say(
                        ui,
                        "A separate, simpler web page. It is on only while you share it, and has its own pairing.",
                    );
                    if ui.button("Open web page sharing").clicked() {
                        self.navigate(Screen::Remote);
                    }
                });
            });
    }

    fn host_switch(&mut self, ui: &mut egui::Ui, status: &HostStatus) {
        if !status.error.is_empty() {
            danger(ui, &status.error);
        }
        if !status.supported {
            ui.strong("This system cannot let other devices connect yet");
            say(
                ui,
                "It can use another computer that has macOS or Linux: choose Other computers.",
            );
            return;
        }
        let turning = self.hosting.turning;
        let mut on = turning.unwrap_or(status.on);
        ui.horizontal(|ui| {
            let switch = egui::Checkbox::new(
                &mut on,
                RichText::new("Let my other devices connect")
                    .size(18.)
                    .strong(),
            );
            if ui.add_enabled(turning.is_none(), switch).changed() {
                if !on && status.conversations > 0 {
                    self.hosting.asking = Some(Asking::TurnOff);
                } else {
                    self.host_turn(on, None);
                }
            }
            if turning.is_some() {
                ui.spinner();
            }
        });
        match (turning, status.on) {
            (Some(true), _) => say(ui, "Turning on…"),
            (Some(false), _) => say(ui, "Turning off. Open conversations are being saved…"),
            (None, true) => {
                ui.horizontal_wrapped(|ui| {
                    ui.colored_label(good(ui), "On");
                    one_line(ui, RichText::new(format!("as {}", status.name)), 260.);
                    ui.label(RichText::new(format!("at {}", status.address)).color(muted(ui)));
                });
                say(
                    ui,
                    if status.background {
                        "It runs in the background. Closing this app does not stop it. Devices can connect only while this computer is awake."
                    } else {
                        "It was started in a terminal, and ends when that is closed."
                    },
                );
            }
            (None, false) => say(
                ui,
                "Off. Use Obey Voice on this computer from another one, with its microphone and speaker.",
            ),
        }
        if status.on && status.local_only {
            danger(
                ui,
                "This computer is not on a network, so no other device can reach it.",
            );
        }
        if !status.keys.is_empty() {
            ui.colored_label(accent(ui), &status.keys);
        }
        if status.updated {
            say(
                ui,
                "Obey Voice was updated. The new version takes over once no conversation is open and no code is waiting.",
            );
        }
        if !status.problem.is_empty() && turning.is_none() {
            // While it is on, this is what keeps it from working.
            let text = if status.on {
                status.problem.clone()
            } else {
                sentence(&format!("It could not start: {}", status.problem))
            };
            danger(ui, &text);
        }
        if let Some(busy) = self.hosting.port_in_use {
            danger(
                ui,
                &format!(
                    "Another program on this computer is using port {}.",
                    busy.port
                ),
            );
            if busy.free != 0
                && ui
                    .button(format!("Use port {} instead", busy.free))
                    .clicked()
            {
                self.host_turn(true, Some(busy.free));
            }
        }
        if !self.hosting.notice.is_empty() {
            ui.label(&self.hosting.notice);
        }
        if self.hosting.asking == Some(Asking::TurnOff) {
            let text = match status.conversations {
                1 => "One conversation is open. Turning this off saves and ends it.".into(),
                n => format!("{n} conversations are open. Turning this off saves and ends them."),
            };
            if let Some(yes) = ask(ui, &text, "Turn off", "Keep it on") {
                self.hosting.asking = None;
                if yes {
                    self.host_turn(false, None);
                }
            }
        }
        if status.login_supported {
            let mut login = status.at_login;
            if ui
                .checkbox(&mut login, "Start when I log in to this computer")
                .changed()
            {
                self.host_device("host_login", "", login);
            }
        }
    }

    pub(super) fn host_code_shown(&mut self, ui: &mut egui::Ui, status: &HostStatus) {
        if !self.hosting.adding {
            if ui.button("Show a code to scan or type").clicked() {
                self.host_code(false);
            }
            return;
        }
        let Some(code) = &status.code else {
            say(
                ui,
                "That code has been used. The device that used it is listed on this screen.",
            );
            if ui.button("New code").clicked() {
                self.host_code(true);
            }
            return;
        };
        let left = code.expires - now();
        say(
            ui,
            "An Obey Voice app with a camera can scan this one: choose Scan a code there.",
        );
        if left > 0 {
            ui.add_space(6.);
            super::adding::squares(ui, &code.squares);
            ui.add_space(6.);
        }
        say(
            ui,
            "On a computer, choose Connect to another computer, then Not listed? Use an address and code, and enter:",
        );
        for (name, value) in [("Address", &code.address), ("Code", &code.code)] {
            ui.horizontal_wrapped(|ui| {
                ui.label(RichText::new(name).color(muted(ui)));
                let text = RichText::new(value).size(20.).monospace();
                ui.label(if left > 0 {
                    text.color(accent(ui))
                } else {
                    text.color(muted(ui)).strikethrough()
                });
                if ui
                    .add_enabled(left > 0, egui::Button::new("Copy"))
                    .on_hover_text(format!("Copy the {}", name.to_lowercase()))
                    .clicked()
                {
                    ui.ctx().copy_text(value.clone());
                }
            });
        }
        ui.horizontal_wrapped(|ui| {
            if left > 0 {
                if ui
                    .button("Copy both")
                    .on_hover_text(
                        "One line to paste into the Address field there, or into a terminal",
                    )
                    .clicked()
                {
                    ui.ctx().copy_text(code.command.clone());
                }
                ui.label(
                    RichText::new(format!(
                        "Works once. Expires in {}:{:02}",
                        left / 60,
                        left % 60
                    ))
                    .color(muted(ui)),
                );
            } else {
                danger(ui, "This code has expired.");
            }
            if ui.button("New code").clicked() {
                self.host_code(true);
            }
        });
    }

    fn host_devices(&mut self, ui: &mut egui::Ui, status: &HostStatus) {
        ui.strong("Your devices");
        ui.label(MEANS);
        if status.devices.is_empty() {
            say(
                ui,
                "None yet. A device appears here once you have allowed it, or it has used a code.",
            );
        }
        let waiting = status.devices.iter().filter(|d| !d.allowed);
        let allowed = status.devices.iter().filter(|d| d.allowed);
        for device in waiting.chain(allowed) {
            ui.push_id(&device.id, |ui| {
                ui.separator();
                self.host_device_row(ui, device);
            });
        }
    }

    fn host_device_row(&mut self, ui: &mut egui::Ui, device: &Device) {
        let stop = Asking::StopAllowing(device.id.clone());
        let remove = Asking::Remove(device.id.clone());
        ui.horizontal(|ui| {
            let width = (ui.available_width() - if device.connected { 360. } else { 270. }).max(110.);
            ui.allocate_ui(egui::vec2(width, 0.), |ui| {
                ui.vertical(|ui| {
                    ui.set_width(width);
                    one_line(ui, RichText::new(&device.name).strong(), width);
                    if !device.allowed {
                        ui.colored_label(accent(ui), "Waiting for you to allow it");
                    } else if device.connected {
                        ui.colored_label(good(ui), "Connected now");
                    } else {
                        let mut seen = format!("Last seen {}", ago(device.last_seen, now()));
                        if device.conversations > 0 {
                            seen += ". A conversation waits for it";
                        }
                        say(ui, &seen);
                    }
                });
            });
            ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                if ui.button("Remove").clicked() {
                    self.hosting.asking = Some(remove.clone());
                }
                if device.connected
                    && ui
                        .button("Disconnect")
                        .on_hover_text("Its windows close now, and do not come back by themselves. What is open there waits ten minutes. It stays allowed, and can connect again.")
                        .clicked()
                {
                    self.host_disconnect(&device.id, &device.name);
                }
                if device.allowed {
                    if ui.button("Stop allowing").clicked() {
                        self.hosting.asking = Some(stop.clone());
                    }
                } else if ui
                    .add(egui::Button::new(RichText::new("Allow").strong()).fill(selected(ui)))
                    .clicked()
                {
                    self.host_device("host_allow", &device.id, true);
                }
            });
        });
        let ends = if device.conversations > 0 {
            " Its conversations here are saved and ended."
        } else {
            ""
        };
        if self.hosting.asking.as_ref() == Some(&stop) {
            let text =
                format!("It can no longer use this computer until you allow it again.{ends}");
            if let Some(yes) = ask(ui, &text, "Stop allowing", "Keep") {
                self.hosting.asking = None;
                if yes {
                    self.host_device("host_allow", &device.id, false);
                }
            }
        } else if self.hosting.asking.as_ref() == Some(&remove) {
            let text = format!("To use it again, add it again.{ends}");
            if let Some(yes) = ask(ui, &text, "Remove device", "Keep") {
                self.hosting.asking = None;
                if yes {
                    self.host_device("host_remove", &device.id, false);
                }
            }
        }
    }
}

/// A question in place, answered with one of two buttons.
pub(super) fn ask(ui: &mut egui::Ui, text: &str, yes: &str, no: &str) -> Option<bool> {
    let mut answer = None;
    let asked = ui
        .vertical(|ui| {
            ui.label(text);
            ui.horizontal_wrapped(|ui| {
                if ui.button(yes).clicked() {
                    answer = Some(true);
                }
                if ui.button(no).clicked() {
                    answer = Some(false);
                }
            });
        })
        .response;
    // Brought into sight once, when it appears.
    let pass = ui.ctx().cumulative_pass_nr();
    let last = ui.data_mut(|data| {
        let last = data.get_temp::<u64>(asked.id);
        data.insert_temp(asked.id, pass);
        last
    });
    if last.is_none_or(|last| last + 1 < pass) {
        asked.scroll_to_me(None);
    }
    answer
}
