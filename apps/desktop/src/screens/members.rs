//! Who is in the conversation that is open, and choosing that.
use crate::app::VoiceApp;
use crate::model::{Members, Persona};
use crate::theme::{accent, muted};
use eframe::egui::containers::menu::{MenuButton, MenuConfig};
use eframe::egui::{self, RichText};
use std::time::{Duration, Instant};

/// How long a choice is shown before the engine has to have confirmed it.
const SETTLES: Duration = Duration::from_secs(2);
const NOTE: &str =
    "Uncheck who should stay out. They do not answer then, also when somebody says their name.";
const ALWAYS_IN: &str = "Always in. Let somebody else answer first to take this one out.";

#[derive(Clone)]
struct Chosen(Instant, Members);

fn is_in(members: &Members, p: &Persona, who: &str) -> bool {
    p.display_name == who || members.everyone || members.ids.contains(&p.id)
}

/// Who is in, in a few words. `who` answers now.
fn words(members: &Members, all: &[Persona], who: &str) -> String {
    let within = all.iter().filter(|p| is_in(members, p, who)).count();
    match within {
        _ if members.everyone || within == all.len() => "Everyone".into(),
        0 | 1 => format!("Only {who}"),
        n => format!("{n} of {}", all.len()),
    }
}

/// Who is in once the persona at `at` went in or out.
fn turned(members: &Members, all: &[Persona], who: &str, at: usize) -> Members {
    let within = |n: usize| is_in(members, &all[n], who) != (n == at);
    if (0..all.len()).all(within) {
        return everyone();
    }
    // One that is not listed, as it cannot answer just now, keeps its place.
    let unlisted = |id: &&String| all.iter().all(|p| p.id != **id);
    let others = members.ids.iter().filter(unlisted).cloned();
    let listed = (0..all.len())
        .filter(|n| within(*n))
        .map(|n| all[n].id.clone());
    Members {
        everyone: false,
        ids: others.chain(listed).collect(),
    }
}

fn everyone() -> Members {
    Members {
        everyone: true,
        ids: Vec::new(),
    }
}

/// A notice for somebody who has this list: the engine names keys of the terminal app.
pub(super) fn told(notice: &str) -> String {
    match notice.split_once(" is not in this conversation;") {
        Some((before, _)) => {
            let name = before.rsplit(": ").next().unwrap_or(before);
            format!(
                "{name} is not in this conversation. Who is here, above the chat, lets them in."
            )
        }
        None => notice.to_owned(),
    }
}

/// The boxes and buttons have their frames in this menu, in a colour that shows on it.
fn outlined(style: &mut egui::Style) {
    let widgets = &mut style.visuals.widgets;
    for w in [&mut widgets.inactive, &mut widgets.hovered] {
        w.bg_stroke = egui::Stroke::new(1., egui::Color32::from_gray(128).gamma_multiply(0.6));
    }
}

enum Tap {
    InOrOut,
    Answer,
}

fn row(ui: &mut egui::Ui, persona: &Persona, mut within: bool, answers: bool) -> Option<Tap> {
    let mut tap = None;
    ui.horizontal(|ui| {
        ui.scope(|ui| {
            ui.set_width(190.);
            ui.style_mut().wrap_mode = Some(egui::TextWrapMode::Truncate);
            let check = egui::Checkbox::new(&mut within, persona.display_name.as_str());
            if ui.add_enabled(!answers, check).changed() {
                tap = Some(Tap::InOrOut);
            }
        });
        ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
            if answers {
                ui.colored_label(accent(ui), "Answers now")
                    .on_hover_text(ALWAYS_IN);
            } else if ui.small_button("Let answer").clicked() {
                tap = Some(Tap::Answer);
            }
        });
    });
    tap
}

impl VoiceApp {
    /// Nothing with an engine on another computer that cannot choose it (0.8.1 and before).
    pub(super) fn members_button(&mut self, ui: &mut egui::Ui) {
        let Some(there) = self.state.members.clone() else {
            return;
        };
        let personas = match &self.away {
            Some(away) => &away.personas,
            None => &self.personas,
        };
        let all: Vec<Persona> = personas.iter().filter(|p| !p.inactive).cloned().collect();
        if all.len() < 2 {
            return;
        }
        let who = self.state.name.clone();
        let chosen = egui::Id::unique(("members-chosen", &self.state.session_id));
        let members = ui
            .data(|d| d.get_temp::<Chosen>(chosen))
            .filter(|c| c.0.elapsed() < SETTLES)
            .map_or(there, |c| c.1);
        let (mut next, mut answer) = (None, None);
        let config = MenuConfig::new()
            .style(outlined)
            .close_behavior(egui::PopupCloseBehavior::CloseOnClickOutside);
        MenuButton::new(format!("Who is here: {}", words(&members, &all, &who)))
            .config(config)
            .ui(ui, |ui| {
                ui.set_width(330.);
                ui.label(RichText::new(NOTE).small().color(muted(ui)));
                let mut whole = (0..all.len()).all(|n| is_in(&members, &all[n], &who));
                if ui
                    .checkbox(&mut whole, "Everyone")
                    .on_hover_text("Including personas you add later")
                    .changed()
                {
                    next = Some(if whole {
                        everyone()
                    } else {
                        let only = all.iter().filter(|p| p.display_name == who);
                        Members {
                            everyone: false,
                            ids: only.map(|p| p.id.clone()).collect(),
                        }
                    });
                }
                ui.separator();
                egui::ScrollArea::vertical()
                    .max_height(360.)
                    .show(ui, |ui| {
                        ui.set_width(ui.available_width() - 14.);
                        ui.spacing_mut().item_spacing.y = 4.;
                        for (n, persona) in all.iter().enumerate() {
                            let within = is_in(&members, persona, &who);
                            match row(ui, persona, within, persona.display_name == who) {
                                Some(Tap::InOrOut) => next = Some(turned(&members, &all, &who, n)),
                                Some(Tap::Answer) => answer = Some(persona.id.clone()),
                                None => {}
                            }
                        }
                    });
            });
        if let Some(next) = next {
            let ids = match next.everyone {
                true => "all".into(),
                false => next.ids.join(","),
            };
            self.action("members", &ids, false);
            ui.data_mut(|d| d.insert_temp(chosen, Chosen(Instant::now(), next)));
            ui.ctx().request_repaint_after(SETTLES);
        }
        if let Some(id) = answer {
            self.action("persona", &id, false);
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn all() -> Vec<Persona> {
        ["Ada", "Bo", "Cy"]
            .map(|n| Persona {
                id: n.to_lowercase(),
                display_name: n.into(),
                ..Default::default()
            })
            .into()
    }

    fn some(ids: &[&str]) -> Members {
        Members {
            everyone: false,
            ids: ids.iter().map(|i| i.to_string()).collect(),
        }
    }

    #[test]
    fn who_is_here_in_words() {
        assert_eq!(words(&everyone(), &all(), "Ada"), "Everyone");
        assert_eq!(words(&some(&["ada", "bo"]), &all(), "Ada"), "2 of 3");
        assert_eq!(words(&some(&["ada"]), &all(), "Ada"), "Only Ada");
        // The one that answers is in, also when the list does not say so yet.
        assert_eq!(words(&some(&["bo"]), &all(), "Ada"), "2 of 3");
    }

    #[test]
    fn one_goes_out_and_comes_back() {
        let out = turned(&everyone(), &all(), "Ada", 1);
        assert_eq!(out, some(&["ada", "cy"]));
        assert_eq!(turned(&out, &all(), "Ada", 1), everyone());
    }

    #[test]
    fn one_that_is_not_listed_keeps_its_place() {
        let out = turned(&some(&["ada", "away"]), &all(), "Ada", 2);
        assert_eq!(out, some(&["away", "ada", "cy"]));
    }

    #[test]
    fn a_notice_names_the_list_and_not_keys() {
        let from = "Error: admit response: Milo is not in this conversation; press space on that name in /personas to add it";
        assert_eq!(
            told(from),
            "Milo is not in this conversation. Who is here, above the chat, lets them in."
        );
        assert_eq!(told("Saved: all of it"), "Saved: all of it");
    }

    #[test]
    fn an_engine_that_cannot_choose_says_nothing() {
        let read = |v| {
            serde_json::from_value::<crate::model::State>(v)
                .unwrap()
                .members
        };
        assert_eq!(read(serde_json::json!({})), None);
        assert_eq!(
            read(serde_json::json!({"members":{"everyone":true}})),
            Some(everyone())
        );
        assert_eq!(
            read(serde_json::json!({"members":{"everyone":false,"ids":["bo"]}})),
            Some(some(&["bo"]))
        );
    }
}
