mod decision_setup;
mod editor;
mod layout;
pub(crate) mod storage;
pub(crate) mod stt;
#[cfg(test)]
mod tests;

use super::{card, field};
use crate::app::VoiceApp;
use crate::model::{Purpose, Screen};
use crate::theme::muted;
use eframe::egui;
use eframe::egui::RichText;

impl VoiceApp {
    pub(super) fn settings(&mut self, ui: &mut egui::Ui) {
        egui::Panel::left("settings_sections")
            .exact_size(130.)
            .resizable(false)
            .frame(egui::Frame::NONE)
            .show(ui, |ui| {
                egui::ScrollArea::vertical()
                    .id_salt("settings_sections_scroll")
                    .show(ui, |ui| {
                        for (index, &(id, title)) in layout::SECTIONS.iter().enumerate() {
                            if index == 9 {
                                ui.separator();
                                ui.label("More settings");
                            }
                            if ui
                                .selectable_value(&mut self.group, id.into(), title)
                                .changed()
                            {
                                self.search.clear();
                            }
                        }
                    });
            });
        egui::CentralPanel::default()
            .frame(egui::Frame::NONE)
            .show(ui, |ui| {
                self.settings_content(ui);
            });
    }

    fn settings_content(&mut self, ui: &mut egui::Ui) {
        ui.heading(layout::title(&self.group));
        if ui
            .add_enabled(!self.active, egui::Button::new("Run guided setup"))
            .clicked()
        {
            self.open_setup();
        }
        if self.group == "workers" && ui.button("Open worker policy and running jobs").clicked() {
            self.navigate(Screen::Workers);
        }
        ui.horizontal(|ui| {
            ui.add(egui::TextEdit::singleline(&mut self.search).hint_text("Find a setting…"));
            if ui.button("Reload").clicked() {
                self.command(&["config", "get", "--json"], Purpose::SettingsValues);
            }
        });
        if !self.settings_persona.is_null() {
            ui.collapsing("Default persona overrides", |ui| {
                ui.label(
                    "Persona model and voice choices can override these application defaults.",
                );
                ui.monospace(
                    serde_json::to_string_pretty(&self.settings_persona).unwrap_or_default(),
                );
            });
        }
        if self.group == "models" {
            ui.horizontal(|ui| {
                if ui.button("Check models").clicked() {
                    self.start_task(
                        "Model status",
                        vec!["models".into(), "status".into(), "--json".into()],
                    );
                }
                if ui.button("Install required models").clicked() {
                    self.start_task(
                        "Install models",
                        vec!["models".into(), "ensure".into(), "--json".into()],
                    );
                }
                if ui.button("Run diagnostics").clicked() {
                    self.start_task("Diagnostics", vec!["doctor".into()]);
                }
            });
        }
        let provider = self.values["brain_provider"]["value"]
            .as_str()
            .unwrap_or("ollama")
            .to_owned();
        let keys = layout::visible_keys(&self.schema, &self.group, &self.search, &provider);
        egui::ScrollArea::vertical()
            .id_salt(("settings_scroll", &self.group, &self.search))
            .show(ui, |ui| {
 if self.group=="brain" && self.search.is_empty() {self.decision_model_setup(ui);}
                if self.group == "models" && self.search.is_empty() { self.model_storage(ui); }
                if self.group == "stt" && self.search.is_empty() { self.stt_model_setup(ui); }
                if self.group == "brain" && provider == "obey" && self.search.is_empty() {
                    card(ui, super::provider_choices::obey_route_notice);
                    self.obey_catalog_ui(ui);
                }
                if self.group == "advanced" || (!self.search.is_empty() && ["tray", "menu bar", "desktop", "quit"].iter().any(|word| self.search.to_lowercase().contains(word))) {
                    card(ui, |ui| self.desktop_settings(ui));
                }
                if self.group == "speakers" && self.search.is_empty() {
                    card(ui, |ui| {
                        ui.strong("Voice registration");
                        if self.away.is_some() { ui.label("A voice is registered at the computer it is used on. Leave this conversation to register one here."); }
                        else if !self.active { ui.label("Open a voice conversation, then return here to register a voice using its microphone."); }
                        field(ui, "Speaker name", &mut self.enroll_name);
                        ui.checkbox(&mut self.enroll_owner, "Register as your voice (owner)");
                        if self.state.enrollment.active {
                            let e = &self.state.enrollment;
                            ui.label(if e.processing { format!("Learning {}’s voice…", e.name) } else { format!("Recording {} · clip {} of 3 · {:.1} seconds", e.name, e.clip, e.seconds) });
                            if ui.button("Cancel registration").clicked() { self.action("enroll_cancel", "", false); }
                        } else if ui.add_enabled(self.active && self.away.is_none() && self.state.voice_available && !self.enroll_name.trim().is_empty(), egui::Button::new("Record voice samples")).clicked() {
                            self.action("enroll", &self.enroll_name.clone(), self.enroll_owner);
                        }
                        for name in if self.away.is_none() { self.state.speaker_names.clone() } else { vec![] } { ui.horizontal(|ui| {
                            ui.label(&name);
                            if ui.small_button("Remove registration…").clicked() { self.confirm = Some((format!("Remove the voice registration for {name}?"), vec!["@enroll_remove".into(),name])); }
                        }); }
                        if self.away.is_none() { ui.label(&self.state.settings_message); }
                    });
                }
                if self.group == "voice" && self.active && self.away.is_none() && self.search.is_empty() {
                    ui.horizontal(|ui| {
                        if ui.button("Preview saved voice").clicked() {
                            let voice = super::provider_choices::saved_voice(&self.values);
                            self.action("preview", &voice, false);
                        }
                        if ui.button("Stop preview").clicked() { self.action("preview_stop", "", false); }
                        ui.label(&self.state.settings_message);
                    });
                }
                let claude: Vec<_> = keys.iter().filter(|s| self.search.is_empty() && self.group == "advanced" && s.key.starts_with("claude_")).cloned().collect();
                for spec in keys.iter().filter(|s| !claude.iter().any(|c| c.key == s.key)) {
                    if provider == "ollama" && spec.key == "ollama_model" { continue; }
                    if !self.search.is_empty() {
                        ui.label(RichText::new(layout::title(layout::section(spec))).small().color(muted(ui)));
                    }
                    if self.group == "stt" && self.search.is_empty() && stt::is_model_key(&spec.key) && spec.key != stt::selected_model_key(&self.values) { continue; }
                    self.setting_editor(ui, spec);
                }
                if provider == "ollama"
                    && keys.iter().any(|spec| spec.key == "ollama_model")
                {
                    self.ollama_model_picker(ui);
                }
                if !claude.is_empty() {
                    ui.collapsing("Claude session management", |ui| {
                        ui.label("Only used by the Claude brain provider. These limits do not affect Ollama, Grok, or Cursor.");
                        for spec in &claude { self.setting_editor(ui, spec); }
                    });
                }
                if self.group == "advanced" {
                    ui.collapsing("Engine diagnostics", |ui| {
                        for line in &self.engine_logs {
                            ui.monospace(line);
                        }
                    });
                }
                self.task_panel(ui);
            });
    }
}
