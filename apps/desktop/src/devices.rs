//! This computer as the host of other devices, and the other computers it can
//! use, as the engine reports them. The engine decides everything.
use crate::model::Persona;
use serde::Deserialize;
use std::time::{Instant, SystemTime, UNIX_EPOCH};

#[derive(Clone, Default, Deserialize)]
#[serde(default)]
pub struct HostStatus {
    pub supported: bool,
    pub on: bool,
    pub at_login: bool,
    pub login_supported: bool,
    pub background: bool,
    pub name: String,
    pub address: String,
    pub local_only: bool,
    pub updated: bool,
    pub conversations: usize,
    pub code: Option<Code>,
    pub devices: Vec<Device>,
    /// A device that asks to be added.
    pub request: Option<Request>,
    /// Devices on the same network find this computer by themselves.
    pub nearby: bool,
    /// Why they do not, where they should.
    pub nearby_problem: String,
    /// The state in a few words, for the way to the screen.
    pub in_use: String,
    pub problem: String,
    /// API keys that conversations here may lack, for the person to set.
    pub keys: String,
    pub error: String,
}
#[derive(Clone, Default, Deserialize)]
#[serde(default)]
pub struct Request {
    pub id: String,
    pub name: String,
    pub digits: String,
}
#[derive(Clone, Default, Deserialize)]
#[serde(default)]
pub struct Code {
    pub code: String,
    pub address: String,
    pub expires: i64,
    pub command: String,
    /// The QR code: '1' for a dark square and '0' for a light one, with the margin.
    pub squares: Vec<String>,
}
#[derive(Clone, Default, Deserialize)]
#[serde(default)]
pub struct Device {
    pub id: String,
    pub name: String,
    pub allowed: bool,
    pub connected: bool,
    pub conversations: usize,
    pub last_seen: i64,
}
#[derive(Clone, Copy, Default, Deserialize)]
#[serde(default)]
pub struct PortInUse {
    pub port: u16,
    pub free: u16,
}

/// Something about to be taken from devices, that is said before it is done.
#[derive(Clone, PartialEq)]
pub enum Asking {
    TurnOff,
    StopAllowing(String),
    Remove(String),
}

/// The screen "Use on another device".
#[derive(Default)]
pub struct Hosting {
    /// None until the engine has said how it is.
    pub status: Option<HostStatus>,
    /// The state it is being changed to.
    pub turning: Option<bool>,
    pub port_in_use: Option<PortInUse>,
    pub asking: Option<Asking>,
    /// The address and code are shown.
    pub adding: bool,
    pub notice: String,
    /// The engine has been told that this screen is on view.
    pub attending: bool,
    /// When the request there is now was first shown.
    pub asked_at: Option<Instant>,
    /// The last request that was answered here.
    pub answered: Option<String>,
}

#[derive(Clone, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct Computer {
    pub id: String,
    pub name: String,
    pub address: String,
}
#[derive(Clone, Default, Deserialize)]
#[serde(default)]
pub struct Known {
    #[serde(flatten)]
    pub computer: Computer,
    /// looking, ready, or why it cannot be used, which `message` says.
    pub state: String,
    pub message: String,
    pub open: Vec<Open>,
    pub saved: Vec<Saved>,
}
#[derive(Clone, Default, Deserialize)]
#[serde(default)]
pub struct Open {
    pub id: String,
    pub started: i64,
    pub links: usize,
    pub text: bool,
}
#[derive(Clone, Default, Deserialize)]
#[serde(default)]
pub struct Saved {
    pub id: String,
    pub title: String,
    pub persona: String,
    pub turns: usize,
    pub updated: i64,
    pub open_on: String,
    pub yours: bool,
}
#[derive(Clone, Default, Deserialize)]
#[serde(default)]
pub struct KnownList {
    pub device_name: String,
    pub computers: Vec<Known>,
    pub echo_removal: bool,
    pub error: String,
}

/// A computer that says it is on the local network.
#[derive(Clone, Default, Deserialize)]
#[serde(default)]
pub struct Nearby {
    pub id: String,
    pub name: String,
    pub known: bool,
}
#[derive(Clone, Default, Deserialize)]
#[serde(default)]
pub struct Search {
    pub found: Vec<Nearby>,
    pub done: bool,
}
/// A request to be let in, that waits for the person at the other computer.
#[derive(Clone, Default, Deserialize)]
#[serde(default)]
pub struct Asked {
    pub request: u64,
    pub name: String,
    pub digits: String,
}
/// Why a computer did not let this one in.
#[derive(Deserialize)]
pub struct Refused {
    pub kind: String,
    pub message: String,
}

/// The screen "Connect to another computer".
#[derive(Default)]
pub struct Others {
    /// The screen that the engine was last told of.
    pub watched: Option<crate::model::Screen>,
    pub list: Option<KnownList>,
    pub address: String,
    pub code: String,
    pub device_name: String,
    pub nearby: Option<Search>,
    /// The request to a computer, by its ID, and that computer's name.
    pub asking: Option<(u64, String)>,
    pub asked: Option<Asked>,
    /// The address and code are shown.
    pub by_code: bool,
    pub pairing: Option<u64>,
    pub pair_error: String,
    pub forgetting: Option<String>,
    pub typed_only: bool,
    pub search: String,
    pub all_saved: Option<String>,
    /// How the last conversation ended, and whether that needs attention.
    pub notice: Option<(String, bool)>,
}

/// The conversation in the chat screen, when it is on another computer.
#[derive(Default)]
pub struct Away {
    pub computer: Computer,
    pub request: u64,
    pub cancelled: bool,
    pub reconnecting: Option<Instant>,
    pub sound: bool,
    pub sound_problem: String,
    pub personas: Vec<Persona>,
    pub ending: bool,
    /// The microphone was paused for a screen about something else.
    pub mic_paused: bool,
}

pub fn now() -> i64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map_or(0, |d| d.as_secs() as i64)
}

pub fn ago(then: i64, now: i64) -> String {
    let some = |n: i64, unit: &str| format!("{n} {unit}{} ago", if n == 1 { "" } else { "s" });
    match now - then {
        _ if then <= 0 => "never".into(),
        ..60 => "just now".into(),
        s @ 60..3600 => some(s / 60, "minute"),
        s @ 3600..86400 => some(s / 3600, "hour"),
        s => some(s / 86400, "day"),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn times_are_said_plainly() {
        let now = 1_000_000_000;
        for (then, want) in [
            (0, "never"),
            (now + 5, "just now"),
            (now - 59, "just now"),
            (now - 60, "1 minute ago"),
            (now - 7200, "2 hours ago"),
            (now - 86400 * 3, "3 days ago"),
        ] {
            assert_eq!(ago(then, now), want);
        }
    }
    #[test]
    fn what_the_engine_reports_is_read() {
        let status: HostStatus = serde_json::from_value(serde_json::json!({
            "supported": true, "on": true, "name": "Studio", "address": "192.0.2.20:7263",
            "conversations": 1, "since": "2026-01-01T00:00:00Z",
            "code": {"code": "482913-ABCD-EFGH-JKLM-NPQR", "expires": 5, "address": "a", "command": "c"},
            "devices": [{"id": "1", "name": "Laptop", "allowed": false, "paired": 4, "last_seen": 5}]
        }))
        .unwrap();
        assert!(status.on && !status.devices[0].allowed);
        assert_eq!(status.code.unwrap().expires, 5);
        let list: KnownList = serde_json::from_value(serde_json::json!({
            "device_name": "Laptop", "echo_removal": true,
            "computers": [{"id": "9", "name": "Studio", "address": "a", "state": "ready",
                "open": [{"id": "c", "links": 0, "started": 3, "yours": true}],
                "saved": [{"id": "s", "title": "Plans", "turns": 4, "updated": 3}]}]
        }))
        .unwrap();
        assert_eq!(list.computers[0].computer.name, "Studio");
        assert_eq!(list.computers[0].saved[0].turns, 4);
    }
}
