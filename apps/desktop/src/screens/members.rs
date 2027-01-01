//! Who is in the conversation that is open, and choosing that.
use super::one_line;
use crate::app::VoiceApp;
use crate::model::{Members, Persona};
use crate::theme::{accent, muted};
use eframe::egui::containers::menu::{MenuButton, MenuConfig};
use eframe::egui::{self, RichText};
use std::time::{Duration, Instant};

/// How long a choice is shown before the engine has to have confirmed it.
const SETTLES: Duration = Duration::from_secs(2);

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
        let config =
            MenuConfig::new().close_behavior(egui::PopupCloseBehavior::CloseOnClickOutside);
        MenuButton::new(format!("Who is here: {}", words(&members, &all, &who)))
            .config(config)
            .ui(ui, |ui| {
                ui.set_width(330.);
                if !self.reachable() {
                    ui.disable();
                }
                let note = "Uncheck who should stay out. They do not answer then, also when somebody says their name.";
                ui.label(RichText::new(note).small().color(muted(ui)));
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
                egui::ScrollArea::vertical().max_height(360.).show(ui, |ui| {
                    for (n, persona) in all.iter().enumerate() {
                        let answers = persona.display_name == who;
                        ui.horizontal(|ui| {
                            let mut within = is_in(&members, persona, &who);
                            let name = RichText::new(&persona.display_name);
                            let check = egui::Checkbox::without_text(&mut within);
                            let check = ui.add_enabled(!answers, check);
                            check.widget_info(|| {
                                egui::WidgetInfo::selected(
                                    egui::Role::CheckBox,
                                    !answers,
                                    is_in(&members, persona, &who),
                                    &persona.display_name,
                                )
                            });
                            one_line(ui, name, 170.);
                            ui.with_layout(
                                egui::Layout::right_to_left(egui::Align::Center),
                                |ui| {
                                    if answers {
                                        ui.colored_label(accent(ui), "Answers now").on_hover_text(
                                            "Always in. Let somebody else answer first to take this one out.",
                                        );
                                    } else if ui.small_button("Let answer").clicked() {
                                        answer = Some(persona.id.clone());
                                    }
                                },
                            );
                            if check.changed() {
                                next = Some(turned(&members, &all, &who, n));
                            }
                        });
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
