use crate::app::VoiceApp;
use crate::model::Timer;
use crate::theme;
use eframe::egui::{self, Color32, RichText};
use std::time::Duration;

const BAR_CELLS: usize = 10;

/// The timer's colour: the accent, amber in its last minute, red in its last
/// ten seconds, pulsing four times a second there.
fn urgency_color(ui: &egui::Ui, urgency: &str, time: f64) -> Color32 {
    let dark = ui.visuals().dark_mode;
    match urgency {
        "final" => {
            let red = if dark {
                Color32::from_rgb(255, 95, 87)
            } else {
                Color32::from_rgb(200, 40, 40)
            };
            if pulse_off(time) {
                red.gamma_multiply(0.45)
            } else {
                red
            }
        }
        "soon" if dark => Color32::from_rgb(254, 188, 46),
        "soon" => Color32::from_rgb(176, 112, 0),
        _ => theme::accent(ui),
    }
}

fn pulse_off(time: f64) -> bool {
    (time * 4.0) as i64 % 2 == 1
}

fn done_color(ui: &egui::Ui) -> Color32 {
    if ui.visuals().dark_mode {
        Color32::from_rgb(255, 121, 198)
    } else {
        Color32::from_rgb(190, 40, 130)
    }
}

/// How many of the bar's cells are still lit.
fn lit_cells(fraction: f32) -> usize {
    ((fraction.clamp(0.0, 1.0) * BAR_CELLS as f32).ceil() as usize).min(BAR_CELLS)
}

/// The row redraws quickly while a timer is in its last seconds or a fired
/// timer's name is resolving.
fn wants_fast_repaint(done: &str, timers: &[Timer]) -> bool {
    !done.is_empty() || timers.iter().any(|t| t.urgency == "final")
}

fn draining_bar(ui: &mut egui::Ui, fraction: f32, color: Color32) {
    let cell = egui::vec2(7.0, 10.0);
    let gap = 2.0;
    let size = egui::vec2(BAR_CELLS as f32 * (cell.x + gap) - gap, cell.y);
    let (rect, _) = ui.allocate_exact_size(size, egui::Sense::hover());
    let lit = lit_cells(fraction);
    for i in 0..BAR_CELLS {
        let min = rect.min + egui::vec2(i as f32 * (cell.x + gap), 0.0);
        let r = egui::Rect::from_min_size(min, cell);
        if i < lit {
            ui.painter().rect_filled(r, 1.5, color);
        } else {
            ui.painter().rect_stroke(
                r,
                1.5,
                egui::Stroke::new(1.0, theme::muted(ui).gamma_multiply(0.6)),
                egui::StrokeKind::Inside,
            );
        }
    }
}

impl VoiceApp {
    pub(super) fn timer_cue(&mut self, ui: &mut egui::Ui) {
        let done = self.state.timer_done.clone();
        let timers = self.state.timers.clone();
        if done.is_empty() && timers.is_empty() {
            return;
        }
        if wants_fast_repaint(&done, &timers) {
            ui.ctx().request_repaint_after(Duration::from_millis(250));
        }
        let time = ui.input(|i| i.time);
        let mut cancel = None;
        ui.horizontal_wrapped(|ui| {
            ui.label(
                RichText::new("TIMERS")
                    .monospace()
                    .strong()
                    .color(theme::accent(ui)),
            );
            ui.label(RichText::new("▸").monospace().color(theme::muted(ui)));
            if !done.is_empty() {
                ui.label(
                    RichText::new(&done)
                        .monospace()
                        .strong()
                        .color(done_color(ui)),
                );
            }
            for timer in &timers {
                let color = urgency_color(ui, &timer.urgency, time);
                ui.label(RichText::new(&timer.name).monospace().strong().color(color));
                if timer.fraction >= 0.0 {
                    draining_bar(ui, timer.fraction, color);
                } else {
                    ui.label(RichText::new("@").monospace().color(theme::muted(ui)));
                }
                ui.label(
                    RichText::new(&timer.clock)
                        .monospace()
                        .strong()
                        .color(color),
                );
                if ui
                    .small_button("×")
                    .on_hover_text(format!("Cancel timer {}", timer.id))
                    .clicked()
                {
                    cancel = Some(timer.id.clone());
                }
                ui.add_space(8.0);
            }
        });
        if let Some(id) = cancel {
            self.action("timer_cancel", &id, false);
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn timer(urgency: &str) -> Timer {
        Timer {
            urgency: urgency.into(),
            ..Timer::default()
        }
    }

    #[test]
    fn bar_lights_cells_for_the_time_left() {
        assert_eq!(lit_cells(1.0), 10);
        assert_eq!(lit_cells(0.55), 6);
        assert_eq!(lit_cells(0.01), 1);
        assert_eq!(lit_cells(0.0), 0);
        assert_eq!(lit_cells(-1.0), 0);
    }

    #[test]
    fn repaints_fast_only_near_the_end_or_while_a_name_resolves() {
        assert!(!wants_fast_repaint("", &[timer("calm"), timer("soon")]));
        assert!(wants_fast_repaint("", &[timer("calm"), timer("final")]));
        assert!(wants_fast_repaint("TEA ▸ DONE", &[]));
    }

    #[test]
    fn pulse_alternates_four_times_a_second() {
        assert!(!pulse_off(0.0));
        assert!(pulse_off(0.3));
        assert!(!pulse_off(0.5));
    }

    #[test]
    fn state_reads_timers_and_tolerates_null() {
        let state: crate::model::State = serde_json::from_value(serde_json::json!({
            "timers": [{"id": "1", "label": "tea", "due_at": "2026-11-29T15:00:00Z", "length_seconds": 600,
                "name": "TEA", "clock": "09:58", "fraction": 0.99, "urgency": "calm"}],
            "timer_done": "BREAD ▸ DONE"
        }))
        .unwrap();
        assert_eq!(state.timers.len(), 1);
        assert_eq!(state.timers[0].name, "TEA");
        assert_eq!(state.timers[0].clock, "09:58");
        assert_eq!(state.timer_done, "BREAD ▸ DONE");
        let empty: crate::model::State =
            serde_json::from_value(serde_json::json!({"timers": null})).unwrap();
        assert!(empty.timers.is_empty());
    }
}
