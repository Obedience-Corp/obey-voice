//! "Connect to another computer": the ones this computer can use from here.
use super::host::ask;
use super::{card, danger, good, one_line, say, sentence};
use crate::app::VoiceApp;
use crate::devices::{Known, Saved, ago, now};
use crate::model::Purpose;
use crate::theme::{muted, selected};
use eframe::egui::{self, RichText};

/// How many saved conversations are listed before all of them are asked for.
const SOME: usize = 5;

impl VoiceApp {
    pub(super) fn computers_screen(&mut self, ui: &mut egui::Ui) {
        egui::ScrollArea::vertical()
            .id_salt("computers")
            .auto_shrink([false, false])
            .show(ui, |ui| {
                if let Some((text, bad)) = self.others.notice.clone() {
                    let text = sentence(&text);
                    card(ui, |ui| {
                        if bad {
                            danger(ui, &text);
                        } else {
                            ui.label(text);
                        }
                    });
                    ui.add_space(12.);
                }
                let Some(list) = self.others.list.clone() else {
                    ui.spinner();
                    return;
                };
                if !list.error.is_empty() {
                    danger(ui, &sentence(&list.error));
                }
                for known in &list.computers {
                    ui.push_id(&known.computer.id, |ui| {
                        card(ui, |ui| self.computer(ui, known, &list.device_name));
                    });
                    ui.add_space(12.);
                }
                if !list.computers.is_empty() {
                    card(ui, |ui| self.sound_here(ui, list.echo_removal));
                    ui.add_space(12.);
                }
                if list.computers.is_empty() || self.others.pairing.is_some() {
                    card(ui, |ui| {
                        ui.strong(if list.computers.is_empty() {
                            "Use Obey Voice on another of your computers"
                        } else {
                            "Add another computer"
                        });
                        self.pair_form(ui);
                    });
                } else {
                    card(ui, |ui| {
                        egui::CollapsingHeader::new("Add another computer")
                            .default_open(!self.others.pair_error.is_empty())
                            .show(ui, |ui| self.pair_form(ui));
                    });
                }
            });
    }

    fn pair_form(&mut self, ui: &mut egui::Ui) {
        ui.label("Its conversations, personas, models and files are used, with the microphone and speaker of the computer you are at.");
        say(
            ui,
            "There, open Obey Voice and choose Use on another device. It shows an address and a code.",
        );
        let pairing = self.others.pairing;
        ui.add_enabled_ui(pairing.is_none(), |ui| {
            for (label, hint, value) in [
                (
                    "Address",
                    "192.0.2.20, or paste the whole line copied there",
                    &mut self.others.address,
                ),
                ("Code", "482913-XXXX-XXXX-XXXX-XXXX", &mut self.others.code),
                (
                    "What to call this device there",
                    "",
                    &mut self.others.device_name,
                ),
            ] {
                let label = ui.label(RichText::new(label).color(muted(ui)));
                ui.add(
                    egui::TextEdit::singleline(value)
                        .hint_text(hint)
                        .desired_width(ui.available_width().min(460.)),
                )
                .labelled_by(label.id);
            }
        });
        if !self.others.pair_error.is_empty() {
            danger(ui, &sentence(&self.others.pair_error));
        }
        ui.horizontal(|ui| {
            if let Some(id) = pairing {
                ui.spinner();
                ui.label("Connecting…");
                if ui.button("Cancel").clicked() {
                    self.cancel_request(id);
                }
            } else if ui
                .add_enabled(
                    self.connected && !self.others.address.trim().is_empty(),
                    egui::Button::new(RichText::new("Connect").strong()).fill(selected(ui)),
                )
                .clicked()
            {
                self.pair();
            }
        });
    }

    fn computer(&mut self, ui: &mut egui::Ui, known: &Known, device: &str) {
        let name = &known.computer.name;
        ui.horizontal(|ui| {
            let width = (ui.available_width() - 110.).max(120.);
            ui.vertical(|ui| {
                ui.set_width(width);
                one_line(ui, RichText::new(name).size(20.).strong(), width);
                say(ui, &known.computer.address);
            });
            ui.with_layout(egui::Layout::right_to_left(egui::Align::Min), |ui| {
                if ui.button("Forget").clicked() {
                    self.others.forgetting = Some(known.computer.id.clone());
                }
            });
        });
        if self.others.forgetting.as_ref() == Some(&known.computer.id) {
            let text = "This computer forgets it, and needs a new code to connect again. Nothing saved there is deleted.";
            if let Some(yes) = ask(ui, text, "Forget computer", "Keep") {
                self.others.forgetting = None;
                if yes {
                    self.request(
                        "computer_forget",
                        serde_json::json!({"computer_id": known.computer.id}),
                        Purpose::Ignore,
                    );
                }
            }
        }
        match known.state.as_str() {
            "ready" => self.computer_ready(ui, known),
            "looking" => {
                ui.horizontal(|ui| {
                    ui.spinner();
                    ui.label("Looking for it…");
                });
            }
            "not_allowed" => {
                ui.horizontal_wrapped(|ui| {
                    ui.spinner();
                    ui.strong(format!("Waiting for {name} to allow this device"));
                });
                ui.label(format!(
                    "At {name}, open Use on another device and choose Allow beside “{device}”. This goes on by itself."
                ));
            }
            "unreachable" | "busy" => {
                danger(ui, &sentence(&known.message));
                say(ui, "Trying again by itself.");
            }
            _ => {
                danger(ui, &sentence(&known.message));
            }
        }
    }

    fn computer_ready(&mut self, ui: &mut egui::Ui, known: &Known) {
        let to = &known.computer;
        let free = !self.active && !self.starting;
        let typed = self.others.typed_only;
        ui.horizontal_wrapped(|ui| {
            if ui
                .add_enabled(
                    free,
                    egui::Button::new(RichText::new("+ New conversation").strong())
                        .fill(selected(ui)),
                )
                .clicked()
            {
                self.begin_away(to.clone(), "", "", typed);
            }
            ui.colored_label(good(ui), "Ready");
        });
        for open in &known.open {
            ui.horizontal_wrapped(|ui| {
                let begun = ago(open.started, now());
                if open.links > 0 {
                    say(
                        ui,
                        &format!("A conversation begun {begun} is open in another window of this computer."),
                    );
                    return;
                }
                if ui.add_enabled(free, egui::Button::new("Go back to it")).clicked() {
                    self.begin_away(to.clone(), &open.id, "", typed || open.text);
                }
                ui.label(format!(
                    "You left a conversation open, begun {begun}{}.",
                    if open.text { ", typing only" } else { "" }
                ));
            });
        }
        if known.saved.is_empty() {
            say(ui, "Conversations saved there will be listed here.");
            return;
        }
        ui.separator();
        ui.label(
            RichText::new(format!("SAVED ON {}", to.name.to_uppercase()))
                .small()
                .color(muted(ui)),
        );
        let all = self.others.all_saved.as_ref() == Some(&to.id);
        if all {
            ui.add(
                egui::TextEdit::singleline(&mut self.others.search)
                    .hint_text("Search conversations…"),
            );
        }
        let wanted = self.others.search.to_lowercase();
        let found = known.saved.iter().filter(|s| {
            !all || format!("{} {}", s.title, s.persona)
                .to_lowercase()
                .contains(&wanted)
        });
        for saved in found.take(if all { usize::MAX } else { SOME }) {
            if self.saved_there(ui, saved, free, !known.open.is_empty()) {
                self.begin_away(to.clone(), "", &saved.id, typed);
            }
        }
        if known.saved.len() > SOME {
            let label = if all {
                "Show fewer".into()
            } else {
                format!("Show all {}", known.saved.len())
            };
            if ui.button(label).clicked() {
                self.others.search.clear();
                self.others.all_saved = (!all).then(|| to.id.clone());
            }
        }
    }

    fn saved_there(&self, ui: &mut egui::Ui, saved: &Saved, free: bool, above: bool) -> bool {
        let mut chosen = false;
        ui.horizontal(|ui| {
            let width = (ui.available_width() - 90.).max(120.);
            ui.vertical(|ui| {
                ui.set_width(width);
                let title = if saved.title.is_empty() {
                    "Untitled conversation"
                } else {
                    &saved.title
                };
                one_line(ui, RichText::new(title), width);
                let mut about = format!("{} · {} turns", ago(saved.updated, now()), saved.turns);
                if !saved.persona.is_empty() {
                    about = format!("{} · {about}", saved.persona);
                }
                if !saved.open_on.is_empty() {
                    about = if saved.yours && !above {
                        "Being saved…".into()
                    } else if saved.yours {
                        "Open now. Go back to it above".into()
                    } else {
                        format!("Open now on {}", saved.open_on)
                    };
                }
                one_line(ui, RichText::new(about).small().color(muted(ui)), width);
            });
            ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                chosen = ui
                    .add_enabled(free && saved.open_on.is_empty(), egui::Button::new("Open"))
                    .clicked();
            });
        });
        chosen
    }

    fn sound_here(&mut self, ui: &mut egui::Ui, echo_removal: bool) {
        ui.strong("Sound at this computer");
        ui.checkbox(
            &mut self.others.typed_only,
            "Type only: do not use this computer's microphone and speaker",
        );
        let mut remove = echo_removal;
        if ui
            .add_enabled(
                !self.others.typed_only,
                egui::Checkbox::new(&mut remove, "Echo removal, to interrupt by speaking"),
            )
            .changed()
        {
            self.command(
                &[
                    "config",
                    "set",
                    "voice_frontend",
                    if remove { "nlms" } else { "off" },
                    "--json",
                ],
                Purpose::SettingSave("voice_frontend".into()),
            );
        }
        say(
            ui,
            "It keeps replies from this computer's speaker out of its microphone. Interrupting by voice also needs Barge-in, in the settings of the other computer. Both apply to the next conversation you open.",
        );
    }
}
