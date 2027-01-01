//! Who is in the conversation that is open, and choosing that.
use crate::app::VoiceApp;
use crate::model::{Members, Persona};
use crate::theme::rows::{self, ROW};
use crate::theme::{accent, muted};
use eframe::egui::{self, Rect, RichText, pos2, vec2};
use std::time::{Duration, Instant};

/// How long a choice is shown before the engine has to have confirmed it.
const SETTLES: Duration = Duration::from_secs(2);
/// The height of all but the list.
const AROUND: f32 = 190.;
const NOTE: &str = "Whoever is off stays out, also when somebody says their name.";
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

enum Tap {
    InOrOut,
    Answer,
}

/// A persona that is not answering. A press anywhere but on "Let answer" puts it in or out.
fn row(
    ui: &mut egui::Ui,
    persona: &Persona,
    within: bool,
    r: Rect,
    end: (usize, usize),
) -> Option<Tap> {
    let name = persona.display_name.as_str();
    let id = egui::Id::unique(("member", &persona.id));
    let tap = ui.interact(r, id, egui::Sense::click());
    tap.widget_info(|| {
        egui::WidgetInfo::selected(egui::Role::CheckBox, ui.is_enabled(), within, name)
    });
    let over = tap.hovered() || tap.has_focus();
    let mid = r.center().y;
    let text = rows::line(ui, "Let answer", 13., 500., 90.);
    let right = r.right() - 14. - 40. - 14.;
    let hit = Rect::from_min_max(
        pos2(right - text.width() - 10., mid - 15.),
        pos2(right + 8., mid + 15.),
    );
    let answer = ui.interact(hit, id.with("answer"), egui::Sense::click());
    answer.widget_info(|| {
        egui::WidgetInfo::labeled(
            egui::Role::Button,
            ui.is_enabled(),
            format!("Let {name} answer"),
        )
    });
    if over || answer.hovered() {
        rows::light_up(ui, r, end.0, end.1);
    }
    let strength = if within { 1. } else { 0.45 };
    rows::badge(ui, pos2(r.left() + 30., mid), 16., name, strength);
    let ink = ui
        .visuals()
        .text_color()
        .gamma_multiply(if within { 1. } else { 0.55 });
    let width = hit.left() - r.left() - 64.;
    rows::line(ui, name, 15., 520., width).put(ui, pos2(r.left() + 58., mid), ink);
    let color = if answer.hovered() || answer.has_focus() {
        accent(ui)
    } else {
        muted(ui).gamma_multiply(if over { 1. } else { 0.7 })
    };
    let left = right - text.width();
    text.put(ui, pos2(left, mid), color);
    rows::switch(ui, id, pos2(r.right() - 14., mid), within);
    if answer
        .on_hover_cursor(egui::CursorIcon::PointingHand)
        .clicked()
    {
        return Some(Tap::Answer);
    }
    tap.clicked().then_some(Tap::InOrOut)
}

/// The button: the first few who are in, and how many.
fn opener(ui: &mut egui::Ui, within: &[&str], words: &str) -> egui::Response {
    const STEP: f32 = 15.;
    let label = rows::line(ui, words, 14., 450., 160.);
    let faces = within.len().min(4);
    let wide = 30. + STEP * faces.saturating_sub(1) as f32;
    let size = vec2(
        wide + label.width() + 22.,
        ui.spacing().interact_size.y.max(37.),
    );
    let (r, tap) = ui.allocate_exact_size(size, egui::Sense::click());
    tap.widget_info(|| {
        let said = format!("Who is here: {words}");
        egui::WidgetInfo::labeled(egui::Role::Button, ui.is_enabled(), said)
    });
    let look = ui.style().interact(&tap);
    ui.painter().rect(
        r,
        18.5,
        look.weak_bg_fill,
        look.bg_stroke,
        egui::StrokeKind::Inside,
    );
    let ink = look.text_color();
    for n in (0..faces).rev() {
        let at = pos2(r.left() + 19. + STEP * n as f32, r.center().y);
        rows::badge(ui, at, 12.5, within[n], 1.);
    }
    label.put(ui, pos2(r.left() + wide + 9., r.center().y), ink);
    tap.on_hover_text("Who is here")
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
        // The one that answers comes first.
        let mut within = vec![who.as_str()];
        let others: Vec<usize> = (0..all.len())
            .filter(|n| all[*n].display_name != who)
            .collect();
        let named = others.iter().filter(|n| is_in(&members, &all[**n], &who));
        within.extend(named.map(|n| all[*n].display_name.as_str()));
        let words = words(&members, &all, &who);
        let button = opener(ui, &within, &words);
        let whole = (0..all.len()).all(|n| is_in(&members, &all[n], &who));
        let (mut next, mut answer) = (None, None);
        // What is left below the button, so that the list never covers it.
        let below = ui.ctx().content_rect().bottom() - button.rect.bottom();
        // Half a row at the end shows that there are more.
        let rows = ((below - AROUND) / ROW - 0.5).floor().clamp(2., 7.) + 0.5;
        egui::Popup::menu(&button)
            .close_behavior(egui::PopupCloseBehavior::CloseOnClickOutside)
            .frame(egui::Frame::window(ui.style()).inner_margin(16))
            .gap(8.)
            .show(|ui| {
                ui.set_width(340.);
                ui.spacing_mut().item_spacing.y = 10.;
                let (top, _) = ui.allocate_exact_size(vec2(340., 22.), egui::Sense::hover());
                let ink = ui.visuals().text_color();
                let at = pos2(top.left() + 4., top.center().y);
                rows::line(ui, "Who is here", 18., 650., 200.).put(ui, at, ink);
                let count = rows::line(ui, &words, 14., 450., 120.);
                let at = pos2(top.right() - 4. - count.width(), top.center().y);
                count.put(ui, at, muted(ui));
                rows::group(ui, 1, |ui, _, r| {
                    let mid = r.center().y;
                    rows::badge(ui, pos2(r.left() + 30., mid), 16., &who, 1.);
                    let now = rows::line(ui, "Answers now", 13., 550., 100.);
                    let left = r.right() - 14. - now.width();
                    let width = left - r.left() - 70.;
                    rows::line(ui, &who, 15., 600., width).put(ui, pos2(r.left() + 58., mid), ink);
                    now.put(ui, pos2(left, mid), accent(ui));
                    ui.interact(r, egui::Id::unique("member-now"), egui::Sense::hover())
                        .on_hover_text(ALWAYS_IN);
                });
                let count = others.len() + 1;
                egui::ScrollArea::vertical()
                    .max_height(ROW * rows)
                    .show(ui, |ui| {
                        rows::group(ui, count, |ui, n, r| {
                            if n > 0 {
                                let n = (others[n - 1], n);
                                let persona = &all[n.0];
                                match row(
                                    ui,
                                    persona,
                                    is_in(&members, persona, &who),
                                    r,
                                    (n.1, count),
                                ) {
                                    Some(Tap::InOrOut) => {
                                        next = Some(turned(&members, &all, &who, n.0))
                                    }
                                    Some(Tap::Answer) => answer = Some(persona.id.clone()),
                                    None => {}
                                }
                                return;
                            }
                            let id = egui::Id::unique("member-everyone");
                            let tap = ui.interact(r, id, egui::Sense::click());
                            tap.widget_info(|| {
                                egui::WidgetInfo::selected(
                                    egui::Role::CheckBox,
                                    ui.is_enabled(),
                                    whole,
                                    "Everyone",
                                )
                            });
                            if tap.hovered() || tap.has_focus() {
                                rows::light_up(ui, r, 0, count);
                            }
                            let mid = r.center().y;
                            rows::people(ui, pos2(r.left() + 30., mid), muted(ui));
                            rows::line(ui, "Everyone", 15., 520., 180.).put(
                                ui,
                                pos2(r.left() + 58., mid),
                                ink,
                            );
                            rows::switch(ui, id, pos2(r.right() - 14., mid), whole);
                            if tap
                                .on_hover_text("Including personas you add later")
                                .clicked()
                            {
                                next = Some(if whole { only(&all, &who) } else { everyone() });
                            }
                        });
                    });
                ui.label(RichText::new(NOTE).small().color(muted(ui)));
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

fn only(all: &[Persona], who: &str) -> Members {
    let ids = all.iter().filter(|p| p.display_name == who);
    Members {
        everyone: false,
        ids: ids.map(|p| p.id.clone()).collect(),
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
