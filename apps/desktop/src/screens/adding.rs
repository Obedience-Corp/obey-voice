//! Adding a device by comparing six digits, at both ends.
use super::{card, good, one_line, say};
use crate::app::VoiceApp;
use crate::devices::{HostStatus, Request};
use crate::theme::{accent, muted, selected};
use eframe::egui::{self, RichText};
use std::time::Duration;

/// What allowing a device gives it, wherever one is allowed.
pub(super) const MEANS: &str = "Only for a device of yours. From it, one can do anything you can do at this computer: run commands, read and change files, use your accounts.";

fn spaced(digits: &str) -> String {
    match digits.split_at_checked(3) {
        Some((first, last)) => format!("{first} {last}"),
        None => digits.into(),
    }
}

fn large(ui: &mut egui::Ui, digits: &str) {
    ui.add_space(6.);
    ui.label(
        RichText::new(spaced(digits))
            .size(46.)
            .monospace()
            .strong()
            .color(accent(ui)),
    );
    ui.add_space(6.);
}

/// Black on white in any theme, which is what a camera reads.
pub(super) fn squares(ui: &mut egui::Ui, rows: &[String]) {
    let Some(across) = rows.first().map(String::len).filter(|n| *n > 0) else {
        return;
    };
    // Whole pixels, so that no line shows between two squares.
    let scale = ui.ctx().pixels_per_point();
    let side = (6. * scale).round() / scale;
    let size = side * egui::vec2(across as f32, rows.len() as f32);
    let (rect, answer) = ui.allocate_exact_size(size, egui::Sense::hover());
    answer.widget_info(|| {
        egui::WidgetInfo::labeled(egui::Role::Image, true, "QR code with the address and code")
    });
    let paint = ui.painter();
    let corner = (rect.min * scale).round() / scale;
    paint.rect_filled(
        egui::Rect::from_min_size(corner, size),
        0.,
        egui::Color32::WHITE,
    );
    for (y, row) in rows.iter().enumerate() {
        for (x, _) in row.bytes().enumerate().filter(|(_, b)| *b == b'1') {
            let at = corner + side * egui::vec2(x as f32, y as f32);
            let square = egui::Rect::from_min_size(at, egui::Vec2::splat(side));
            paint.rect_filled(square, 0., egui::Color32::BLACK);
        }
    }
}

impl VoiceApp {
    pub(super) fn host_request(&mut self, ui: &mut egui::Ui, request: &Request) {
        ui.label(
            RichText::new(format!(
                "{} wants to use this computer. Does it show {}?",
                request.name,
                spaced(&request.digits)
            ))
            .size(20.)
            .strong(),
        );
        large(ui, &request.digits);
        ui.label(MEANS);
        ui.add_space(8.);
        let ready = self.can_answer();
        if !ready {
            ui.ctx().request_repaint_after(Duration::from_millis(100));
        }
        ui.horizontal_wrapped(|ui| {
            let allow = egui::Button::new(RichText::new("Allow").strong()).fill(selected(ui));
            for (button, allow, hint) in [
                (allow, true, "If it shows the same six digits."),
                (
                    egui::Button::new("Don't allow"),
                    false,
                    "If it shows others, or is not yours.",
                ),
            ] {
                if ui.add_enabled(ready, button).on_hover_text(hint).clicked() {
                    self.host_answer(&request.id, &request.name, allow);
                }
            }
        });
    }

    /// How to add a device: what to do at it, with the code a step away.
    pub(super) fn host_add(&mut self, ui: &mut egui::Ui, status: &HostStatus) {
        ui.strong("Add a device");
        if !status.nearby {
            if !status.nearby_problem.is_empty() {
                ui.colored_label(accent(ui), &status.nearby_problem);
            }
            self.host_code_shown(ui, status);
            return;
        }
        ui.label(format!(
            "On your other device, open Obey Voice and choose Connect to another computer. It finds {} by itself, and then asks here. Keep this screen open until it does.",
            status.name
        ));
        if self.hosting.adding {
            ui.separator();
            self.host_code_shown(ui, status);
        } else if ui
            .button("Use a code to scan or type instead")
            .on_hover_text(
                "For a device on another network, or one that does not find this computer.",
            )
            .clicked()
        {
            self.host_code(false);
        }
    }

    /// While the person at the other computer decides.
    pub(super) fn asked_card(&mut self, ui: &mut egui::Ui) {
        let Some((id, name)) = self.others.asking.clone() else {
            return;
        };
        card(ui, |ui| {
            if let Some(asked) = self.others.asked.clone() {
                ui.label(
                    RichText::new(format!(
                        "Does {} show {}?",
                        asked.name,
                        spaced(&asked.digits)
                    ))
                    .size(20.)
                    .strong(),
                );
                large(ui, &asked.digits);
                ui.label("If it does, choose Allow there. This goes on by itself. If it shows others, choose Don't allow.");
            } else {
                ui.horizontal_wrapped(|ui| {
                    ui.spinner();
                    ui.label(format!("Asking {name}…"));
                });
            }
            if ui.button("Stop asking").clicked() {
                self.others.asking = None;
                self.others.asked = None;
                self.cancel_request(id);
            }
        });
        ui.add_space(12.);
    }

    pub(super) fn nearby_card(&mut self, ui: &mut egui::Ui) {
        ui.strong("On this network");
        let found = self.nearby();
        let free = self.connected && self.others.asking.is_none();
        for computer in &found {
            ui.push_id(&computer.id, |ui| {
                ui.horizontal(|ui| {
                    let width = (ui.available_width() - 110.).max(120.);
                    ui.allocate_ui(egui::vec2(width, 0.), |ui| {
                        ui.set_width(width);
                        one_line(ui, RichText::new(&computer.name).size(18.), width);
                    });
                    let connect =
                        egui::Button::new(RichText::new("Connect").strong()).fill(selected(ui));
                    if ui
                        .add_enabled(free, connect)
                        .on_hover_text(
                            "It asks the person there. Both computers show six digits first.",
                        )
                        .clicked()
                    {
                        self.ask_computer(computer);
                    }
                });
            });
        }
        if !self.others.nearby.as_ref().is_some_and(|s| s.done) {
            ui.horizontal_wrapped(|ui| {
                ui.spinner();
                ui.label("Looking for computers…");
            });
        } else if found.is_empty() {
            ui.label("No other computer found yet. On it, open Obey Voice, choose Use on another device, and turn on Let my other devices connect. It has to be awake, and on the same network as this one.");
            if cfg!(target_os = "macos") {
                say(
                    ui,
                    "On this Mac, System Settings > Privacy & Security > Local Network has to allow Obey Voice.",
                );
            }
        }
        ui.add_space(6.);
        let label = ui.label(RichText::new("Call this device").color(muted(ui)));
        ui.add(
            egui::TextEdit::singleline(&mut self.others.device_name)
                .desired_width(ui.available_width().min(460.)),
        )
        .labelled_by(label.id);
        ui.add_space(6.);
        if self.others.by_code || self.others.pairing.is_some() {
            ui.separator();
            ui.strong("Use an address and code");
            self.pair_form(ui);
        } else if ui.button("Not listed? Use an address and code").clicked() {
            self.others.by_code = true;
        }
    }

    pub(super) fn host_state(&self, ui: &mut egui::Ui) {
        let Some(status) = &self.hosting.status else {
            return;
        };
        if status.in_use.is_empty() {
            return;
        }
        let color = if status.on { good(ui) } else { muted(ui) };
        let width = ui.available_width();
        one_line(ui, RichText::new(&status.in_use).color(color), width);
    }
}
