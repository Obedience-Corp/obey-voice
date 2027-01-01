use super::card;
use super::chat_content::{show_content, split_content};
use super::members::told;
use crate::app::VoiceApp;
use crate::model::Purpose;
use crate::theme::rows::name_color;
use crate::theme::{accent, card as card_color, muted, selected};
use eframe::egui;
use eframe::egui::{Color32, RichText};
use serde_json::json;

impl VoiceApp {
    pub(super) fn chat(&mut self, ui: &mut egui::Ui) {
        if self.starting {
            ui.horizontal(|ui| {
                ui.spinner();
                ui.add(egui::Label::new(&self.status).truncate());
            });
            if self.away.is_some() {
                self.away_opening(ui);
            } else {
                ui.label("Models load when you start a conversation.");
            }
            return;
        }
        if !self.active {
            ui.label("Start or resume a conversation from Home.");
            return;
        }
        self.away_bar(ui);
        if self.away.is_none() && !self.state.work_dir.is_empty() {
            ui.label(format!(
                "Directory: {} ({})",
                self.state.work_dir, self.state.work_dir_source
            ))
            .on_hover_text("This conversation keeps its directory when you switch personas.");
        }
        ui.horizontal_wrapped(|ui| {
            ui.label(RichText::new(&self.state.name).strong().color(accent(ui)));
            if self.state.audio_mode == "native" {
                ui.label("Native audio · experimental").on_hover_text(format!("{} controls · transcription {}. Responses can be inaccurate or claim actions that did not occur.", self.state.audio_controls, self.state.audio_transcript));
            }
            if self.state.audio_mode == "standard" && self.away.is_none() {
                ui.label("Standard audio");
            }
            if let Some(label) = self.state.brain_label() {
                ui.label(label).on_hover_text(
                    "Active persona's brain. Default means the provider chooses its model.",
                );
            }
            if self.away.is_none() {
                ui.label(
                    RichText::new(&self.state.session_id)
                        .small()
                        .color(muted(ui)),
                );
                ui.separator();
            }
            ui.selectable_value(&mut self.activity, false, "Chat");
            ui.selectable_value(&mut self.activity, true, "Activity");
            ui.checkbox(&mut self.show_think, "Show thinking");
        });
        // The recording is kept where the conversation is.
        let record = if self.away.is_some() {
            "Record"
        } else {
            "Record talk"
        };
        let reachable = self.reachable();
        // When only typing, neither the microphone nor the speaker is here.
        let sound = self.away.as_ref().is_none_or(|away| away.sound);
        ui.horizontal_wrapped(|ui| {
            if !reachable {
                ui.disable();
            }
            // Short where the row would otherwise become two.
            let mic = match (self.state.mic, ui.available_width() < 560.) {
                (true, true) => "Pause mic",
                (false, true) => "Resume mic",
                (true, false) => "Pause microphone",
                (false, false) => "Resume microphone",
            };
            if sound
                && ui
                    .add_enabled(self.state.voice_available, egui::Button::new(mic))
                    .clicked()
            {
                self.action("mic", "", !self.state.mic);
            }
            if sound
                && ui
                    .add_enabled(
                        self.state.output_available,
                        egui::Button::new(if !self.state.output_available {
                            "Spoken replies off"
                        } else if self.state.muted {
                            "Unmute voice"
                        } else {
                            "Mute voice"
                        }),
                    )
                    .clicked()
            {
                self.action("audio", "", self.state.muted);
            }
            if ui.button("Interrupt").clicked() {
                self.action("interrupt", "", false);
            }
            let mut recording = ui.button(
                if self.state.recording == "off" || self.state.recording.is_empty() {
                    record
                } else {
                    "Stop recording"
                },
            );
            if let Some(name) = self.away_name() {
                recording = recording.on_hover_text(format!("The recording is kept on {name}"));
            }
            if recording.clicked() {
                self.action(
                    "text",
                    if self.state.recording == "off" || self.state.recording.is_empty() {
                        "/record talk"
                    } else {
                        "/record off"
                    },
                    false,
                );
            }
            if ui.button("Compact").clicked() {
                self.action("text", "/compact", false);
            }
            self.members_button(ui);
        });
        ui.horizontal(|ui| {
            let levels = [
                (self.state.input_level, "Mic"),
                (self.state.output_level, "Voice"),
            ];
            for (level, name) in levels.into_iter().filter(|_| sound) {
                ui.add(
                    egui::ProgressBar::new(level.clamp(0., 1.))
                        .desired_width(110.)
                        .text(name),
                );
            }
            let status = match self.state.status.as_str() {
                "Listening" if !sound => "Ready".into(),
                status => told(status),
            };
            let color = if self.state.error {
                Color32::from_rgb(177, 57, 73)
            } else {
                muted(ui)
            };
            ui.add(egui::Label::new(RichText::new(status).color(color)).truncate());
        });
        self.audio_output_controls(ui);
        self.media_paste(ui);
        self.participation_controls(ui);
        self.work_cue(ui);
        self.timer_cue(ui);
        let height = (ui.available_height()
            - 152.
            - if self.state.attachments.is_empty() {
                0.
            } else {
                self.media.draft_height.clamp(125., 180.) + 12.
            })
        .max(24.);
        egui::ScrollArea::vertical()
            .id_salt(if self.activity { "activity" } else { "chat" })
            .stick_to_bottom(true)
            .auto_shrink([false, false])
            .max_height(height)
            .min_scrolled_height(height)
            .show(ui, |ui| {
                ui.set_min_width(ui.available_width());
                if self.activity {
                    if self.state.activity.is_empty() {
                        ui.label("Tool calls, model timing, and work updates appear here.");
                    }
                    for a in &self.state.activity {
                        ui.horizontal_wrapped(|ui| {
                            ui.label(RichText::new(&a.stage).color(accent(ui)));
                            ui.label(&a.detail);
                            if a.milliseconds > 0 {
                                ui.label(
                                    RichText::new(format!("{} ms", a.milliseconds))
                                        .small()
                                        .color(muted(ui)),
                                );
                            }
                        });
                        ui.separator();
                    }
                } else {
                    if self.state.turns.is_empty() {
                        ui.add_space(35.);
                        ui.label(RichText::new("Ready when you are.").size(25.));
                        ui.label(
                            RichText::new("Speak to your agent, hold Talk, or type below.")
                                .color(muted(ui)),
                        );
                    }
                    let mut recording_action = None;
                    for turn in &self.state.turns {
                        let user = turn.role == "user";
                        let name = if turn.name.is_empty() {
                            if user { "You" } else { "Assistant" }
                        } else {
                            &turn.name
                        };
                        egui::Frame::new()
                            .fill(if user { selected(ui) } else { card_color(ui) })
                            .inner_margin(16)
                            .corner_radius(18)
                            .show(ui, |ui| {
                                ui.set_min_width((ui.available_width() - 10.).max(0.));
                                ui.label(RichText::new(name).small().strong().color(if user {
                                    muted(ui)
                                } else {
                                    name_color(ui, name)
                                }));
                                if self.show_think && !turn.thinking.is_empty() {
                                    ui.label(
                                        RichText::new(&turn.thinking).italics().color(muted(ui)),
                                    );
                                    ui.separator();
                                }
                                show_content(ui, &split_content(&turn.content));
                                self.media.show(ui, &turn.attachments, false);
                                if let Some(recording) = &turn.recording {
                                    ui.horizontal_wrapped(|ui| {
                                        let available = recording.available && !self.state.busy;
                                        if ui
                                            .add_enabled(
                                                available,
                                                egui::Button::new("Replay original"),
                                            )
                                            .clicked()
                                        {
                                            recording_action = Some((
                                                "recording_replay",
                                                format!("{} {}", recording.id, recording.epoch),
                                            ));
                                        }
                                        if ui
                                            .add_enabled(
                                                available && self.state.audio_mode == "native",
                                                egui::Button::new("Transcribe recording"),
                                            )
                                            .clicked()
                                        {
                                            recording_action = Some((
                                                "recording_transcribe",
                                                format!("{} {}", recording.id, recording.epoch),
                                            ));
                                        }
                                        if !recording.available {
                                            ui.small("Original recording unavailable");
                                        }
                                    });
                                }
                            });
                    }
                    if let Some((method, text)) = recording_action {
                        self.request(method, json!({"text":text}), Purpose::Ignore);
                    }
                    for (index, result) in self.state.work_results.iter().enumerate() {
                        card(ui, |ui| {
                            ui.strong("Background result");
                            ui.add(egui::Label::new(result).wrap().selectable(true));
                            if let Some(images) = self.state.work_result_images.get(index) {
                                self.media.show(ui, images, false);
                            }
                        });
                    }
                    for (i, notice) in self.state.notices.iter().enumerate() {
                        ui.push_id(("notice", i), |ui| {
                            card(ui, |ui| {
                                ui.add(
                                    egui::Label::new(RichText::new(told(notice)).color(muted(ui)))
                                        .wrap()
                                        .selectable(true),
                                );
                            });
                        });
                    }
                    if !self.state.thinking.is_empty() {
                        if self.show_think {
                            egui::CollapsingHeader::new("Thinking…")
                                .default_open(true)
                                .show(ui, |ui| {
                                    ui.label(RichText::new(&self.state.thinking).color(muted(ui)));
                                });
                        } else if self.state.response.is_empty() {
                            ui.horizontal(|ui| {
                                ui.spinner();
                                ui.label(RichText::new("Thinking…").color(muted(ui)));
                            });
                        }
                    }
                    if !self.state.response.is_empty() {
                        card(ui, |ui| {
                            ui.label(
                                RichText::new(&self.state.name)
                                    .color(name_color(ui, &self.state.name)),
                            );
                            show_content(ui, &split_content(&self.state.response));
                        });
                    }
                }
            });
        ui.separator();
        if self.composer.starts_with('/') && !self.composer.contains(' ') {
            ui.horizontal_wrapped(|ui| {
                for command in [
                    "/help",
                    if self.away.is_none() {
                        "/settings"
                    } else {
                        "/session"
                    },
                    "/personas",
                    "/workers",
                    "/work",
                    "/think",
                    "/record",
                    "/speakers",
                    "/compact",
                    "/copy",
                    if self.away.is_none() {
                        "/menu"
                    } else {
                        "/timers"
                    },
                ] {
                    if command.starts_with(&self.composer) && ui.small_button(command).clicked() {
                        self.composer = command.into();
                    }
                }
            });
        }
        let attachments = self.state.attachments.clone();
        let removed = if attachments.is_empty() {
            Vec::new()
        } else {
            egui::ScrollArea::vertical()
                .id_salt("draft-images")
                .max_height(180.)
                .auto_shrink([false, true])
                .show(ui, |ui| self.media.show(ui, &attachments, true))
                .inner
        };
        for id in removed {
            self.action("attachment_remove", &id, false);
        }
        let composer_id = ui.make_persistent_id("composer");
        let send_key = ui.memory(|m| m.has_focus(composer_id))
            && ui.input_mut(|i| i.consume_key(egui::Modifiers::NONE, egui::Key::Enter));
        let ctx = ui.ctx().clone();
        ui.add(
            egui::TextEdit::multiline(&mut self.composer)
                .desired_rows(2)
                .desired_width(f32::INFINITY)
                .hint_text("Message your agent…  / for commands")
                .id(composer_id),
        );
        ui.horizontal(|ui| {
            let talk = ui.add_enabled(
                self.state.voice_available
                    && reachable
                    && self.away.as_ref().is_none_or(|away| away.sound),
                egui::Button::new(if self.talk_held {
                    "Release to send"
                } else {
                    "Hold to talk"
                })
                .sense(egui::Sense::click_and_drag()),
            );
            if talk.is_pointer_button_down_on() && !self.talk_held {
                self.talk_held = true;
                self.action("talk_down", "", false);
            }
            if self.talk_held && !ui.input(|i| i.pointer.primary_down()) {
                self.talk_held = false;
                self.action("talk_up", "", false);
            }
            ui.label(
                RichText::new("Enter sends · Shift+Enter adds a line · Ctrl+L pauses mic")
                    .small()
                    .color(muted(ui)),
            );
            ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                if ui
                    .add_enabled(
                        (!self.composer.trim().is_empty() || !self.state.attachments.is_empty())
                            && reachable
                            && self.media.jobs == 0
                            && !self.state.attachment_busy
                            && self.media.submitted.is_none(),
                        egui::Button::new("Send").fill(selected(ui)),
                    )
                    .clicked()
                    || send_key
                {
                    self.submit(&ctx);
                }
            });
        });
    }
}
