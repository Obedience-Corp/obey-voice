use crate::app::VoiceApp;
use eframe::egui;

impl VoiceApp {
    pub(super) fn participation_controls(&mut self, ui: &mut egui::Ui) {
        let Some(settings) = self.state.participation.clone() else {
            return;
        };
        ui.horizontal_wrapped(|ui| {
            ui.label("Agent participation");
            let mut mode = settings.mode.clone();
            egui::ComboBox::from_id_salt("participation-mode")
                .selected_text(&mode)
                .show_ui(ui, |ui| {
                    for value in ["off", "invited", "open"] {
                        ui.selectable_value(&mut mode, value.to_owned(), value);
                    }
                });
            if mode != settings.mode {
                self.action("participation", &mode, false);
            }
            ui.label("Invited: join when asked · Open: one useful addition");
        });
    }
}
