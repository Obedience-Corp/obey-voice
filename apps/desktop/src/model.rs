use serde::Deserialize;
use serde_json::Value;

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum Screen {
    Setup,
    Home,
    Chat,
    Sessions,
    Personas,
    Workers,
    Meeting,
    Library,
    Audiobook,
    Host,
    Computers,
    Remote,
    Settings,
}
impl Screen {
    pub const ALL: [Self; 11] = [
        Self::Home,
        Self::Chat,
        Self::Sessions,
        Self::Personas,
        Self::Workers,
        Self::Meeting,
        Self::Library,
        Self::Audiobook,
        Self::Host,
        Self::Computers,
        Self::Settings,
    ];
    pub fn title(self) -> &'static str {
        match self {
            Self::Setup => "Welcome to Obey",
            Self::Home => "Home",
            Self::Chat => "Conversation",
            Self::Sessions => "Sessions",
            Self::Personas => "Personas",
            Self::Workers => "Workers",
            Self::Meeting => "Meeting",
            Self::Library => "Library",
            Self::Audiobook => "Create audiobook",
            Self::Host => "Use on another device",
            Self::Computers => "Connect to another computer",
            Self::Remote => "Web page for phones and browsers",
            Self::Settings => "Settings",
        }
    }
    /// The name in the narrow sidebar.
    pub fn nav_title(self) -> &'static str {
        match self {
            Self::Computers => "Other computers",
            _ => self.title(),
        }
    }
    /// A screen that a conversation stays open behind.
    pub fn manager(self) -> bool {
        matches!(
            self,
            Self::Personas | Self::Workers | Self::Settings | Self::Host
        )
    }
}
#[derive(Clone, Default, Deserialize)]
#[serde(default)]
pub struct Recording {
    pub id: String,
    pub epoch: u64,
    pub available: bool,
}
#[derive(Clone, Default, Deserialize)]
#[serde(default)]
pub struct Turn {
    pub recording: Option<Recording>,
    #[serde(deserialize_with = "nullable_vec")]
    pub attachments: Vec<crate::app::media::Attachment>,
    pub role: String,
    pub content: String,
    pub name: String,
    pub thinking: String,
}
#[derive(Clone, Default, Deserialize)]
#[serde(default)]
pub struct Activity {
    pub stage: String,
    pub detail: String,
    pub milliseconds: i64,
}
/// One pending timer as the engine's strip draws it. `fraction` is how much
/// is left, 1 down to 0, or -1 for a reminder; `urgency` is calm, soon or final.
#[derive(Clone, Default, Deserialize)]
#[serde(default)]
pub struct Timer {
    pub id: String,
    pub label: String,
    pub due_at: String,
    pub length_seconds: i64,
    pub name: String,
    pub clock: String,
    pub fraction: f32,
    pub urgency: String,
}
#[derive(Clone, Default, Deserialize)]
#[serde(default)]
pub struct Enrollment {
    pub active: bool,
    pub name: String,
    pub clip: u32,
    pub seconds: f32,
    pub processing: bool,
}
#[derive(Clone, Default, Deserialize)]
#[serde(default)]
pub struct State {
    pub output_status: Option<OutputStatus>,
    pub output_capture: Option<OutputCapture>,
    pub output_action_busy: bool,
    pub output_message: String,
    pub output_error: bool,
    pub output_reset_available: bool,
    #[serde(deserialize_with = "nullable_vec")]
    pub attachments: Vec<crate::app::media::Attachment>,
    pub attachment_busy: bool,
    pub attachment_error: String,
    pub participation: Option<ParticipationSettings>,
    pub members: Option<Members>,
    pub work_dir: String,
    pub work_dir_source: String,
    #[serde(deserialize_with = "nullable_vec")]
    pub notices: Vec<String>,
    #[serde(deserialize_with = "nullable_vec")]
    pub work_results: Vec<String>,
    pub worker_threads: std::collections::HashMap<String, Vec<Turn>>,
    #[serde(default)]
    pub work_result_images: Vec<Vec<crate::app::media::Attachment>>,
    pub settings_message: String,
    pub persona_message: String,
    pub enrollment: Enrollment,
    #[serde(deserialize_with = "nullable_vec")]
    pub speaker_names: Vec<String>,
    pub session_id: String,
    pub name: String,
    pub audio_mode: String,
    pub audio_controls: String,
    pub audio_transcript: String,
    pub brain_provider: String,
    pub brain_model: String,
    pub status: String,
    pub error: bool,
    pub mic: bool,
    pub voice_available: bool,
    pub output_available: bool,
    pub muted: bool,
    pub busy: bool,
    pub recording: String,
    pub thinking: String,
    pub response: String,
    pub input_level: f32,
    pub output_level: f32,
    #[serde(deserialize_with = "nullable_vec")]
    pub turns: Vec<Turn>,
    #[serde(deserialize_with = "nullable_vec")]
    pub activity: Vec<Activity>,
    #[serde(deserialize_with = "nullable_vec")]
    pub workers: Vec<Value>,
    pub workers_enabled: bool,
    #[serde(deserialize_with = "nullable_vec")]
    pub timers: Vec<Timer>,
    pub timer_done: String,
}

#[derive(Clone, Default, Deserialize)]
#[serde(default)]
pub struct OutputStatus {
    pub state: String,
    pub last_error: String,
}

#[derive(Clone, Default, Deserialize)]
#[serde(default)]
pub struct OutputCapture {
    pub active: bool,
    pub directory: String,
    pub dropped_events: u64,
    pub limit_reason: String,
}
impl State {
    pub fn brain_label(&self) -> Option<String> {
        let provider = self.brain_provider.trim();
        if provider.is_empty() {
            return None;
        }
        let model = self.brain_model.trim();
        Some(format!(
            "Brain: {provider} · {}",
            if model.is_empty() { "default" } else { model }
        ))
    }
}
fn nullable_vec<'de, D, T>(deserializer: D) -> Result<Vec<T>, D::Error>
where
    D: serde::Deserializer<'de>,
    T: Deserialize<'de>,
{
    Ok(Option::<Vec<T>>::deserialize(deserializer)?.unwrap_or_default())
}
#[derive(Clone, Default, Deserialize)]
#[serde(default)]
pub struct Session {
    pub id: String,
    pub summary: String,
    pub updated_at: String,
    pub provider: String,
    pub model: String,
    pub turns: Option<Vec<Value>>,
}
#[derive(Clone, Default, Deserialize)]
#[serde(default)]
pub struct Persona {
    pub audio: Value,
    pub id: String,
    pub display_name: String,
    pub provider: String,
    pub voice: String,
    pub active: bool,
    pub inactive: bool,
    pub builtin: bool,
}
#[derive(Clone, Default, Deserialize)]
#[serde(default)]
pub struct KeySpec {
    pub key: String,
    pub title: String,
    pub help: String,
    pub group: String,
    #[serde(rename = "type")]
    pub kind: String,
    #[serde(rename = "enum")]
    pub choices: Vec<String>,
    pub suggestions: Vec<String>,
    pub enum_labels: std::collections::HashMap<String, String>,
    pub editable: bool,
    pub secret: bool,
    pub restart_required: bool,
    pub managed_by: String,
    pub default: Value,
    pub allows_empty: bool,
}
#[derive(Default)]
pub struct PersonaForm {
    pub audio: crate::persona_audio::AudioDraft,
    pub audio_check: Option<u64>,
    pub audio_checked_draft: Option<crate::persona_audio::AudioDraft>,
    pub audio_notice: String,
    pub audio_error: bool,
    pub preview_persona: String,
    pub preview_request: Option<u64>,
    pub preview_notice: String,
    pub preview_error: bool,
    pub save_error: String,
    pub starting_directory: String,
    pub original_directory: String,
    pub directory_choices: Vec<Value>,
    pub directory_notice: String,
    pub directory_request: Option<u64>,
    pub browse_request: Option<u64>,
    pub id: String,
    pub name: String,
    pub prompt: String,
    pub brain: String,
    pub model: String,
    pub tts: String,
    pub voice: String,
    pub tier: String,
    pub structured: bool,
    pub open: bool,
}
#[derive(Clone)]
pub enum HostChange {
    Turn,
    Code,
    Device,
    /// Said on the screen once it is done.
    Said(String),
}
#[derive(Clone)]
pub enum Purpose {
    Host(HostChange),
    Pair,
    Ask,
    AwayPersonas,
    EndAway,
    Setup(crate::setup::Operation),
    Sessions,
    Personas,
    PersonaLoad,
    PersonaPreview,
    PersonaAudioCheck,
    PersonaDirectories,
    PersonaBrowse,
    SettingsSchema,
    WorkerConfig,
    SettingsValues,
    ObeyCatalog(String),
    OllamaCatalog(String),
    SpeechVoices,
    SettingSave(String),
    STTProviderSave,
    STTModelSave,
    STTSettingsValues,
    Mutation(String),
    Library,
    Book,
    Meetings,
    Campaigns,
    MeetingRoute,
    MeetingNote(String),
    MeetingPaused(bool),
    MeetingDocument,
    Task,
    MovePlan(String),
    Start,
    Stop,
    Leave,
    MeetingStart,
    MeetingStop,
    Ignore,
}
pub fn string(v: &Value, key: &str) -> String {
    v.get(key)
        .and_then(Value::as_str)
        .unwrap_or_default()
        .to_owned()
}
pub fn display(v: &Value) -> String {
    match v {
        Value::String(s) => s.clone(),
        Value::Null => String::new(),
        _ => v.to_string(),
    }
}

/// Routing can fail with process exit status zero; the receipt is authoritative.
pub fn route_receipt(value: &Value) -> Result<String, String> {
    let detail = string(value, "detail");
    let error = string(value, "error");
    match value["outcome"].as_str() {
        Some("routed" | "delegated") if error.is_empty() => Ok(format!(
            "Notes filed to {}: {}",
            string(value, "destination_id"),
            detail
        )),
        Some("failed") => Err(format!(
            "Meeting routing failed: {}",
            if error.is_empty() { &detail } else { &error }
        )),
        Some("skipped") => Ok("Meeting routing skipped; notes remain local".into()),
        _ => Err(format!("Meeting routing did not confirm delivery: {value}")),
    }
}

#[cfg(test)]
mod tests {
    #[test]
    fn playback_recovery_snapshot_keeps_capture_and_failure_visible() {
        let state: super::State = serde_json::from_value(serde_json::json!({
            "session_id":"kept", "output_reset_available":true,
            "output_status":{"state":"failed","last_error":"Selected output is missing"},
            "output_capture":{"active":true,"directory":"/tmp/capture","dropped_events":2}
        }))
        .unwrap();
        assert!(state.output_reset_available);
        assert_eq!(state.session_id, "kept");
        assert_eq!(state.output_status.unwrap().state, "failed");
        let capture = state.output_capture.unwrap();
        assert!(capture.active);
        assert_eq!(capture.dropped_events, 2);
        let older: super::State = serde_json::from_str("{}").unwrap();
        assert!(!older.output_reset_available);
        assert!(older.output_capture.is_none());
    }
    use super::*;
    #[test]
    fn active_brain_label_uses_snapshot_and_handles_older_engines() {
        let s: State = serde_json::from_str(
            r#"{"name":"Jarvis","brain_provider":"cursor","brain_model":"composer-2.5"}"#,
        )
        .unwrap();
        assert_eq!(
            s.brain_label().as_deref(),
            Some("Brain: cursor · composer-2.5")
        );
        let s: State = serde_json::from_str(r#"{"brain_provider":"claude"}"#).unwrap();
        assert_eq!(s.brain_label().as_deref(), Some("Brain: claude · default"));
        let legacy: State = serde_json::from_str(r#"{"name":"Obey"}"#).unwrap();
        assert_eq!(legacy.brain_label(), None);
    }
    #[test]
    fn null_upstream_lists_are_empty() {
        let s: State =
            serde_json::from_str(r#"{"turns":null,"workers":null,"activity":null,"name":"Obey"}"#)
                .unwrap();
        assert!(s.turns.is_empty());
        assert_eq!(s.name, "Obey");
    }
    #[test]
    fn preserves_reply_identity() {
        let s: State = serde_json::from_str(
            r#"{"name":"Next","turns":[{"role":"assistant","name":"Previous","content":"Hello"}]}"#,
        )
        .unwrap();
        assert_eq!(s.turns[0].name, "Previous");
    }
    #[test]
    fn routing_receipt_detects_failure_even_after_successful_process_exit() {
        assert!(
            route_receipt(&serde_json::json!({"outcome":"failed","error":"camp not found"}))
                .unwrap_err()
                .contains("camp not found")
        );
        assert!(route_receipt(&serde_json::json!({"outcome":"routed","destination_id":"camp:test","detail":"notes/meetings/test.md"})).unwrap().contains("notes/meetings/test.md"));
        assert!(route_receipt(&serde_json::json!({})).is_err());
    }
}

#[derive(Clone, Default, Deserialize)]
#[serde(default)]
pub struct ParticipationSettings {
    pub mode: String,
}

/// Who is in the conversation, besides the persona that answers it.
#[derive(Clone, Default, Deserialize, Debug, PartialEq)]
#[serde(default)]
pub struct Members {
    pub everyone: bool,
    #[serde(deserialize_with = "nullable_vec")]
    pub ids: Vec<String>,
}
