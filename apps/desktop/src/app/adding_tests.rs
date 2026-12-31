//! Adding a device, and the state of the background service, without an engine
//! or a network.
use super::devices_tests::{Bench, alone, shown};
use crate::model::{Purpose, Screen};
use serde_json::{Value, json};
use std::time::{Duration, Instant};

fn host(request: Value) -> Value {
    json!({"supported": true, "on": true, "background": true, "nearby": true, "name": "Studio",
        "address": "192.0.2.20:7263", "in_use": "On · Pocket connected", "request": request,
        "devices": [{"id": "1", "name": "Pocket", "allowed": true, "connected": true}]})
}

#[test]
fn a_request_comes_first_and_is_not_answered_by_accident() {
    if !alone("adding_tests::a_request_comes_first_and_is_not_answered_by_accident") {
        return;
    }
    let mut b = Bench::new();
    b.app.screen = Screen::Host;
    b.event("host", host(Value::Null));
    let text = shown(&mut b);
    for part in [
        "choose Connect to another computer. It finds Studio by itself",
        "Use a code to scan or type instead",
        "It runs in the background. Closing this app does not stop it.",
        "Disconnect\n",
        "Stop allowing\n",
        "Remove\n",
    ] {
        assert!(text.contains(part), "no {part:?} in {text}");
    }
    assert!(!text.contains("482913-"), "a code before it is asked for");

    b.event(
        "host",
        host(json!({"id": "r", "name": "Tablet", "digits": "482913"})),
    );
    assert!(!b.app.can_answer(), "a click meant for something else");
    let text = shown(&mut b);
    let at = |part: &str| {
        text.find(part)
            .unwrap_or_else(|| panic!("no {part:?} in {text}"))
    };
    assert!(
        at("Tablet wants to use this computer. Does it show 482 913?")
            < at("Let my other devices connect")
    );
    assert!(at("run commands") < at("Allow\n") && at("Allow\n") < at("Don't allow\n"));
    b.app.hosting.asked_at = Instant::now().checked_sub(Duration::from_secs(2));
    assert!(b.app.can_answer());

    b.event("host", host(Value::Null));
    assert_eq!(b.app.hosting.notice, "Tablet no longer asks.");
    b.event(
        "host",
        host(json!({"id": "r2", "name": "Tablet", "digits": "482913"})),
    );
    assert!(b.app.hosting.notice.is_empty() && !b.app.can_answer());
    b.app.host_answer("r2", "Tablet", true);
    b.event("host", host(Value::Null));
    assert!(b.app.hosting.notice.is_empty(), "it was answered here");
}

#[test]
fn requests_are_taken_only_while_the_screen_is_on_view() {
    if !alone("adding_tests::requests_are_taken_only_while_the_screen_is_on_view") {
        return;
    }
    let mut b = Bench::new();
    for (screen, hidden, connected, want) in [
        (Screen::Home, false, true, false),
        (Screen::Host, false, true, true),
        (Screen::Host, true, true, false),
        (Screen::Host, false, false, false),
        (Screen::Host, false, true, true),
        (Screen::Computers, false, true, false),
    ] {
        b.app.screen = screen;
        b.app.resident.hidden = hidden;
        b.app.connected = connected;
        b.app.attend();
        assert_eq!(b.app.hosting.attending, want);
    }
}

#[test]
fn the_first_screen_is_told_the_state_too() {
    if !alone("adding_tests::the_first_screen_is_told_the_state_too") {
        return;
    }
    let mut b = Bench::new();
    b.app.screen = Screen::Setup;
    b.event("ready", Value::Null);
    b.app.attend();
    // Setup was done before, so the app goes on to Home by itself.
    b.app.complete_setup(
        crate::setup::Operation::Load,
        Ok(json!({"existing": true, "progress": {"completed": true}})),
    );
    assert!(b.app.screen == Screen::Home);
    b.app.attend();
    assert_eq!(b.app.status, "Demo: host_watch");
    // The engine was started again meanwhile.
    b.app.screen = Screen::Host;
    b.app.attend();
    b.event("ready", Value::Null);
    b.app.hosting.attending = true;
    b.app.attend();
    assert_eq!(b.app.status, "Demo: host_watch");
}

#[test]
fn home_says_whether_devices_can_connect() {
    if !alone("adding_tests::home_says_whether_devices_can_connect") {
        return;
    }
    let mut b = Bench::new();
    b.app.screen = Screen::Home;
    for (status, want) in [
        (json!({"supported": true, "in_use": "Off"}), "Off\n"),
        (host(Value::Null), "On · Pocket connected\n"),
    ] {
        b.event("host", status);
        let text = shown(&mut b);
        assert!(text.contains(want), "no {want:?} in {text}");
    }
}

#[test]
fn a_computer_is_found_asked_and_answers() {
    if !alone("adding_tests::a_computer_is_found_asked_and_answers") {
        return;
    }
    let mut b = Bench::new();
    b.app.screen = Screen::Computers;
    b.event(
        "computers",
        json!({"device_name": "Pocket", "computers": [
        {"id": "a", "name": "Attic", "state": "ready"}, {"id": "b", "name": "Barn", "state": "unpaired"}]}),
    );
    b.event("nearby", json!({"found": [], "done": false}));
    assert!(shown(&mut b).contains("Looking for computers…"));
    b.event("nearby", json!({"found": [], "done": true}));
    assert!(shown(&mut b).contains("No other computer found yet"));
    b.event(
        "nearby",
        json!({"done": true, "found": [{"id": "a", "name": "Attic", "known": true},
        {"id": "b", "name": "Barn", "known": true}, {"id": "s", "name": "Studio"}]}),
    );
    let names: Vec<_> = b.app.nearby().into_iter().map(|n| n.name).collect();
    assert_eq!(
        names,
        ["Barn", "Studio"],
        "one it can use already is not offered"
    );

    let ask = |b: &mut Bench| {
        let studio = b.app.nearby().pop().unwrap();
        b.app.ask_computer(&studio);
        b.app.others.asking.clone().unwrap().0
    };
    let id = ask(&mut b);
    b.event(
        "asked",
        json!({"request": id + 1, "name": "Studio", "digits": "111111"}),
    );
    assert!(b.app.others.asked.is_none(), "digits of another request");
    b.event(
        "asked",
        json!({"request": id, "name": "Studio", "digits": "482913"}),
    );
    let text = shown(&mut b);
    for part in ["Does Studio show 482 913?", "482 913\n", "Stop asking"] {
        assert!(text.contains(part), "no {part:?} in {text}");
    }
    for (kind, by_code) in [("declined", false), ("not_open", false), ("older", true)] {
        let id = ask(&mut b);
        b.app.ask_result(
            id,
            Ok(json!({"refused": {"kind": kind, "message": "Because"}})),
        );
        assert!(b.app.others.asking.is_none() && b.app.others.asked.is_none());
        assert_eq!(b.app.others.notice, Some(("Because".into(), true)));
        assert_eq!(b.app.others.by_code, by_code, "{kind}");
    }
    let (old, new) = (ask(&mut b), ask(&mut b));
    b.app.ask_result(old, Err("too late".into()));
    assert!(b.app.others.asking.is_some(), "an older answer ended it");
    b.app
        .ask_result(new, Ok(json!({"id": "s", "name": "Studio"})));
    assert_eq!(
        b.app.others.notice,
        Some(("Studio allows this device".into(), false))
    );
    ask(&mut b);
    b.app.navigate(Screen::Home);
    assert!(
        b.app.others.asking.is_none(),
        "it asks behind another screen"
    );
}

#[test]
fn a_disconnected_window_goes_back_to_the_list_and_says_so() {
    if !alone("adding_tests::a_disconnected_window_goes_back_to_the_list_and_says_so") {
        return;
    }
    let mut b = Bench::new();
    b.away();
    b.answer(Purpose::Ignore, json!({"result": {}}));
    b.event("away_closed", json!({"how": "disconnected", "message": "Studio disconnected this device. The conversation is still open there"}));
    assert!(b.app.screen == Screen::Computers && !b.app.active && !b.app.starting);
    let (text, bad) = b.app.others.notice.clone().unwrap();
    assert!(text.starts_with("Studio disconnected this device") && !bad);
}
