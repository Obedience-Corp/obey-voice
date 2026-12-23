//! A conversation on another computer, and the screens for devices, without an
//! engine or a network.
use super::VoiceApp;
use crate::backend::Event;
use crate::devices::{Away, Computer};
use crate::model::{Purpose, Screen};
use eframe::egui;
use serde_json::{Value, json};
use std::sync::mpsc::{Receiver, Sender, channel};

/// Demo mode is read while the app is made. It is set in a process of its own
/// so that no other test sees it. False in the one that starts it.
pub(super) fn alone(test: &str) -> bool {
    let test = if test.contains("::") {
        test.to_owned()
    } else {
        format!("devices_tests::{test}")
    };
    if std::env::var_os("OBEY_DEVICES_TEST").is_some() {
        return true;
    }
    assert!(
        std::process::Command::new(std::env::current_exe().unwrap())
            .args(["--exact", &format!("app::{test}")])
            .env("OBEY_DEVICES_TEST", "1")
            .env("OBEY_VOICE_AGENT_DEMO", "1")
            .status()
            .unwrap()
            .success()
    );
    false
}

pub(super) struct Bench {
    pub app: VoiceApp,
    events: Sender<Event>,
    next: u64,
}
impl Bench {
    pub fn new() -> Self {
        let cc = eframe::CreationContext::_new_kittest(Default::default());
        let mut app = VoiceApp::new(&cc);
        let (events, received): (_, Receiver<Event>) = channel();
        app.backend.events = received;
        app.backend.generation = 1;
        app.connected = true;
        Self {
            app,
            events,
            next: 100,
        }
    }
    pub fn event(&mut self, name: &str, data: Value) {
        self.events
            .send(Event::Bridge(1, json!({"event": name, "data": data})))
            .unwrap();
        self.app.poll();
    }
    pub fn answer(&mut self, purpose: Purpose, reply: Value) {
        self.next += 1;
        self.app.pending.insert(self.next, purpose);
        let mut reply = reply;
        reply["id"] = self.next.into();
        self.events.send(Event::Bridge(1, reply)).unwrap();
        self.app.poll();
    }
    pub fn away(&mut self) {
        self.app.away = Some(Away {
            computer: Computer {
                id: "1".into(),
                name: "Studio".into(),
                ..Default::default()
            },
            sound: true,
            ..Default::default()
        });
        self.app.starting = true;
        self.app.screen = Screen::Chat;
        self.answer(Purpose::Start, json!({"result": {}}));
        self.event("away", json!({"reconnecting": false}));
    }
}

#[test]
fn a_conversation_elsewhere_reconnects_and_closes() {
    if !alone("a_conversation_elsewhere_reconnects_and_closes") {
        return;
    }
    let mut b = Bench::new();
    b.away();
    assert!(b.app.active && b.app.reachable());

    b.event("away", json!({"reconnecting": true}));
    assert!(!b.app.reachable());
    b.app.composer = "half a thought".into();
    b.app.submit(&egui::Context::default());
    assert_eq!(
        b.app.composer, "half a thought",
        "nothing is lost meanwhile"
    );
    b.event("away", json!({"reconnecting": false}));
    b.event("away_unsent", json!("sent into nothing"));
    assert_eq!(b.app.composer, "sent into nothing\nhalf a thought");
    assert!(b.app.reachable() && b.app.error.is_some());

    b.event("away_closed", json!({"how": "left"}));
    assert!(!b.app.active && b.app.away.is_none());
    assert!(b.app.screen == Screen::Computers);
    let (text, bad) = b.app.others.notice.clone().unwrap();
    assert!(text.contains("ten minutes") && !bad);

    b.away();
    b.event(
        "away_closed",
        json!({"how": "refused", "message": "Studio no longer allows this device"}),
    );
    let (text, bad) = b.app.others.notice.clone().unwrap();
    assert!(text == "Studio no longer allows this device" && bad);
}

#[test]
fn one_that_does_not_open_says_why_where_it_was_chosen() {
    if !alone("one_that_does_not_open_says_why_where_it_was_chosen") {
        return;
    }
    let mut b = Bench::new();
    for (cancelled, notice) in [(false, true), (true, false)] {
        b.app.away = Some(Away {
            cancelled,
            ..Default::default()
        });
        b.app.starting = true;
        b.app.others.notice = None;
        b.app.screen = Screen::Chat;
        b.answer(Purpose::Start, json!({"error": "Studio is off"}));
        assert!(!b.app.starting && b.app.away.is_none());
        assert!(b.app.screen == Screen::Computers);
        assert_eq!(b.app.others.notice.is_some(), notice);
    }
}

#[test]
fn a_port_in_use_offers_another_and_a_new_host_gets_a_code() {
    if !alone("a_port_in_use_offers_another_and_a_new_host_gets_a_code") {
        return;
    }
    let mut b = Bench::new();
    b.event("host", json!({"supported": true, "devices": []}));
    let turn = || Purpose::Host(crate::model::HostChange::Turn);
    b.answer(
        turn(),
        json!({"result": {"port_in_use": {"port": 7263, "free": 7264}}}),
    );
    assert_eq!(b.app.hosting.port_in_use.map(|p| p.free), Some(7264));
    b.app.hosting.port_in_use = None;
    b.answer(turn(), json!({"result": null}));
    b.app.screen = Screen::Host;
    b.event(
        "host",
        json!({"supported": true, "on": true, "nearby": true, "devices": []}),
    );
    assert!(!b.app.hosting.adding, "the device finds this computer");
    b.event(
        "host",
        json!({"supported": true, "on": true, "devices": []}),
    );
    assert!(b.app.hosting.adding, "without that, a code is the way");
}

const LONG: &str = "The very long name that somebody once gave the computer in the attic studio";

fn many() -> (Value, Value) {
    let devices: Vec<_> = (0..24)
        .map(|n| {
            json!({"id": n.to_string(), "name": format!("{LONG} {n}"), "allowed": n % 3 != 0,
                "connected": n % 3 == 1, "conversations": n % 2, "last_seen": 1_000 * n})
        })
        .collect();
    let computers: Vec<_> = ["ready", "looking", "not_allowed", "unreachable", "unpaired"]
        .iter()
        .enumerate()
        .map(|(n, state)| {
            json!({"id": n.to_string(), "name": format!("{LONG} {n}"), "address": "192.0.2.20:7263", "state": state,
                "message": format!("{LONG} does not answer. Check that it is on and that both are on the same network"),
                "open": [{"id": "c", "started": 5, "links": n % 2}],
                "saved": (0..12).map(|s| json!({"id": s.to_string(), "title": format!("{LONG} {LONG}"), "persona": LONG, "turns": 5, "updated": 9})).collect::<Vec<_>>()})
        })
        .collect();
    let code = json!({"code": "482913-ABCD-EFGH-JKLM-NPQR", "address": "192.0.2.20:7263", "command": "c",
        "expires": crate::devices::now() + 300});
    (
        json!({"supported": true, "on": true, "background": true, "login_supported": true, "local_only": true,
            "updated": true, "name": LONG, "address": "192.0.2.20:7263", "conversations": 12, "keys": LONG,
            "nearby": true, "in_use": LONG, "request": {"id": "r", "name": LONG, "digits": "482913"},
            "code": code, "devices": devices}),
        json!({"device_name": LONG, "computers": computers}),
    )
}

#[test]
fn long_names_and_many_devices_fit_a_small_window() {
    if !alone("long_names_and_many_devices_fit_a_small_window") {
        return;
    }
    let mut b = Bench::new();
    let (host, computers) = many();
    b.event("host", host);
    b.event("computers", computers);
    b.app.hosting.adding = true;
    b.app.hosting.asking = Some(crate::devices::Asking::Remove("1".into()));
    b.app.others.forgetting = Some("0".into());
    b.event(
        "nearby",
        json!({"done": true, "found": [{"id": "n", "name": LONG}, {"id": "4", "name": LONG, "known": true}]}),
    );
    b.app.others.asking = Some((1, LONG.into()));
    b.app.others.asked = Some(crate::devices::Asked {
        request: 1,
        name: LONG.into(),
        digits: "482913".into(),
    });
    b.app.others.by_code = true;
    b.app.others.pair_error = format!("{LONG} did not take the code");
    b.away();
    if let Some(away) = &mut b.app.away {
        away.computer.name = LONG.into();
        away.sound_problem = LONG.into();
        away.reconnecting = Some(std::time::Instant::now());
    }
    let ctx = egui::Context::default();
    // What is left beside the sidebar at the smallest window size.
    let room = egui::vec2(540., 480.);
    for dark in [false, true] {
        crate::theme::apply(&ctx, dark);
        for screen in [
            Screen::Home,
            Screen::Host,
            Screen::Computers,
            Screen::Remote,
            Screen::Chat,
            Screen::Personas,
            Screen::Workers,
            Screen::Settings,
        ] {
            b.app.screen = screen;
            for _ in 0..2 {
                let mut used = egui::Rect::NOTHING;
                let input = egui::RawInput {
                    screen_rect: Some(egui::Rect::from_min_size(egui::Pos2::ZERO, room)),
                    ..Default::default()
                };
                let mut output = ctx.run_ui(input, |ui| {
                    ui.horizontal(|ui| {
                        ui.heading(if screen == Screen::Chat {
                            "Chat"
                        } else {
                            screen.title()
                        });
                        b.app.beside_title(ui, true);
                    });
                    b.app.render_screen(ui);
                    used = ui.min_rect();
                });
                output.textures_delta.clear();
                assert!(
                    used.width() <= room.x + 1.,
                    "{} is {} wide",
                    screen.title(),
                    used.width()
                );
            }
        }
    }
}

fn words(shape: &egui::Shape, into: &mut String) {
    match shape {
        egui::Shape::Text(text) => {
            into.push_str(text.galley.text());
            into.push('\n');
        }
        egui::Shape::Vec(shapes) => shapes.iter().for_each(|shape| words(shape, into)),
        _ => {}
    }
}

/// All the text of the screen, in the order it is drawn.
pub(super) fn shown(b: &mut Bench) -> String {
    let input = egui::RawInput {
        screen_rect: Some(egui::Rect::from_min_size(
            egui::Pos2::ZERO,
            egui::vec2(700., 1600.),
        )),
        ..Default::default()
    };
    let mut output = egui::Context::default().run_ui(input, |ui| b.app.render_screen(ui));
    output.textures_delta.clear();
    let mut text = String::new();
    output
        .shapes
        .iter()
        .for_each(|s| words(&s.shape, &mut text));
    text
}

#[test]
fn a_host_that_is_on_says_what_is_wrong_and_keeps_what_is_open() {
    if !alone("a_host_that_is_on_says_what_is_wrong_and_keeps_what_is_open") {
        return;
    }
    let mut b = Bench::new();
    let asking = crate::devices::Asking::Remove("1".into());
    b.app.screen = Screen::Host;
    b.app.hosting.adding = true;
    let shown = |b: &mut Bench, problem: &str, expires: i64| {
        b.event(
            "host",
            json!({"supported": true, "on": true, "name": "Studio", "address": "192.0.2.20:7263", "problem": problem,
                "code": {"code": "482913-ABCD-EFGH-JKLM-NPQR", "address": "192.0.2.20:7263", "command": "c", "expires": expires},
                "devices": [{"id": "1", "name": "Laptop", "allowed": true}]}),
        );
        self::shown(b)
    };
    let soon = crate::devices::now() + 300;
    shown(&mut b, "", soon);
    b.app.hosting.asking = Some(asking.clone());
    let text = shown(&mut b, "macOS is asking. Choose Allow.", soon);
    for part in [
        "macOS is asking. Choose Allow.\n",
        "482913-ABCD",
        "Laptop",
        "Remove device",
    ] {
        assert!(text.contains(part), "no {part:?} in {text}");
    }
    assert!(!text.contains("could not start"));

    let text = shown(&mut b, "", crate::devices::now() - 1);
    assert!(text.contains("This code has expired.") && !text.contains("Expires in"));
    assert!(b.app.hosting.asking == Some(asking));
}
