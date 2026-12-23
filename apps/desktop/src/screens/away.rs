//! What the chat screen and its managers show for a conversation that runs on
//! another computer.
use super::{card, danger, good, one_line, say, sentence};
use crate::app::VoiceApp;
use crate::model::Screen;
use crate::theme::{accent, muted};
use eframe::egui::{self, Color32, RichText};
use std::time::Duration;

impl VoiceApp {
    /// Beside the title of every screen: which computer the conversation is on,
    /// and the way back to it.
    pub fn beside_title(&mut self, ui: &mut egui::Ui, narrow: bool) {
        if self.active || self.starting {
            self.away_badge(ui, narrow);
        }
        let back = if narrow {
            "Back"
        } else {
            "Back to conversation"
        };
        if self.active && self.screen.manager() && ui.button(back).clicked() {
            self.navigate(Screen::Chat);
        }
    }

    fn away_badge(&mut self, ui: &mut egui::Ui, narrow: bool) {
        let Some(away) = &self.away else { return };
        let name = away.computer.name.clone();
        let (color, mut text) = if away.reconnecting.is_some() {
            (
                waiting(ui),
                format!("Reconnecting to {}…", away.computer.name),
            )
        } else {
            (good(ui), format!("On {}", away.computer.name))
        };
        let (dot, _) = ui.allocate_exact_size(egui::vec2(10., 28.), egui::Sense::hover());
        ui.painter().circle_filled(dot.center(), 5., color);
        // What is beside it is never pushed out by a long name.
        let beside = match (self.screen == Screen::Chat, narrow) {
            (false, true) => 100.,
            _ => 230.,
        };
        let width = (ui.available_width() - beside).max(30.);
        let mut size = 18.;
        if width < 220. {
            size = 16.;
            if away.reconnecting.is_some() {
                // The line below has the name.
                text = "Reconnecting…".into();
            }
        }
        one_line(ui, RichText::new(text).size(size).color(color), width);
        if self.active && self.screen == Screen::Chat {
            self.away_buttons(ui, &name);
        }
    }

    /// Under the title of a screen that manages this computer.
    pub fn away_note(&self, ui: &mut egui::Ui) {
        let Some(name) = self.away_name() else { return };
        let text = match self.screen {
            Screen::Settings => format!(
                "These are the settings of the computer you are at. They do not change the conversation on {name}, which is not listening while you are here."
            ),
            Screen::Host => format!(
                "This is about the computer you are at, not {name}. The conversation there is not listening while you are here."
            ),
            _ => return,
        };
        ui.colored_label(accent(ui), text);
        ui.add_space(8.);
    }

    /// Beside the badge in the chat screen.
    fn away_buttons(&mut self, ui: &mut egui::Ui, name: &str) {
        let ending = self.away.as_ref().is_some_and(|away| away.ending);
        if ui
            .button("Leave")
            .on_hover_text(format!(
                "Close this and keep the conversation open on {name}"
            ))
            .clicked()
        {
            self.navigate(Screen::Computers);
            return;
        }
        if ui
            .add_enabled(self.active && !ending, egui::Button::new("End and save"))
            .on_hover_text(format!("End the conversation and save it on {name}"))
            .clicked()
        {
            self.end_away();
        }
    }

    /// One line, so that the conversation has the room it has here.
    pub(super) fn away_bar(&mut self, ui: &mut egui::Ui) {
        let Some(away) = &self.away else { return };
        let name = away.computer.name.clone();
        let (ending, sound, problem) = (away.ending, away.sound, away.sound_problem.clone());
        let line = |text: String| RichText::new(text).size(12.);
        if ending && away.reconnecting.is_some() {
            ui.colored_label(
                waiting(ui),
                line(format!(
                    "No connection to {name}. The conversation is saved and ended when it answers again."
                )),
            );
        } else if let Some(since) = away.reconnecting {
            ui.ctx().request_repaint_after(Duration::from_secs(1));
            ui.colored_label(
                waiting(ui),
                line(format!(
                    "No connection to {name} for {} s. The conversation goes on there, and this returns to it by itself.",
                    since.elapsed().as_secs()
                )),
            );
        } else if ending {
            ui.label(line(format!("Saving the conversation on {name}…")));
        } else {
            let mut text =
                "Leave keeps it open there for ten minutes. End and save closes it.".to_owned();
            if !self.state.work_dir.is_empty() {
                text += &format!(" Folder there: {}", self.state.work_dir);
            }
            one_line(ui, line(text).color(muted(ui)), ui.available_width());
        }
        if !sound {
            say(ui, "Typing only: the microphone and speaker are not used.");
        } else if !problem.is_empty() {
            ui.horizontal_wrapped(|ui| {
                danger(ui, &sentence(&problem));
                if ui.button("Use them here").clicked() {
                    self.request(
                        "away_sound",
                        serde_json::json!({}),
                        crate::model::Purpose::Ignore,
                    );
                }
            });
        }
    }

    /// Shown while the conversation is being opened there.
    pub(super) fn away_opening(&mut self, ui: &mut egui::Ui) {
        ui.label("The first reply can take longer, while models load there.");
        if ui.button("Cancel").clicked() {
            self.cancel_away();
        }
    }

    pub(super) fn away_personas(&mut self, ui: &mut egui::Ui) {
        let Some(away) = &self.away else { return };
        let (name, personas) = (away.computer.name.clone(), away.personas.clone());
        ui.label(format!(
            "Personas of {name}. Choose who answers next. They are created and edited at {name}."
        ));
        if !self.state.persona_message.is_empty() {
            ui.label(&self.state.persona_message);
        }
        if personas.is_empty() && ui.button("Load them again").clicked() {
            self.load_away_personas();
        }
        egui::ScrollArea::vertical().show(ui, |ui| {
            for persona in personas {
                card(ui, |ui| {
                    ui.horizontal(|ui| {
                        let width = (ui.available_width() - 160.).max(120.);
                        ui.vertical(|ui| {
                            ui.set_width(width);
                            one_line(
                                ui,
                                RichText::new(&persona.display_name).size(18.).strong(),
                                width,
                            );
                            let about = format!("{} · {}", persona.provider, persona.voice);
                            one_line(ui, RichText::new(about).color(muted(ui)), width);
                        });
                        let answering = persona.display_name == self.state.name;
                        ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                            if answering {
                                ui.colored_label(accent(ui), "Answering now");
                            } else if ui
                                .add_enabled(
                                    self.reachable(),
                                    egui::Button::new("Use in this chat"),
                                )
                                .clicked()
                            {
                                self.action("persona", &persona.id, false);
                            }
                        });
                    });
                });
            }
        });
    }
}

fn waiting(ui: &egui::Ui) -> Color32 {
    if ui.visuals().dark_mode {
        Color32::from_rgb(254, 188, 46)
    } else {
        Color32::from_rgb(158, 98, 0)
    }
}
