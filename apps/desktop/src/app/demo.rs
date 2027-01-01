use crate::app::VoiceApp;
use crate::model::{Persona, Session, State, Turn};

impl VoiceApp {
    pub(super) fn seed_demo(&mut self) {
        self.status = "Demo · no microphone or saved changes".into();
        // The checked-in engine schema keeps preview controls representative
        // without starting the bridge or reading the user's configuration.
        let schema: serde_json::Value = serde_json::from_str(include_str!(
            "../../../../cmd/obey-voice/cmd/testdata/config-schema.json"
        ))
        .expect("the engine schema fixture must be valid JSON");
        self.schema = serde_json::from_value(schema["keys"].clone())
            .expect("the engine schema fixture must contain settings");
        self.values = serde_json::Value::Object(
            self.schema
                .iter()
                .map(|spec| {
                    (
                        spec.key.clone(),
                        serde_json::json!({"value": spec.default, "source": "default"}),
                    )
                })
                .collect(),
        );
        self.personas = vec![
            Persona {
                id: "obey".into(),
                display_name: "Obey".into(),
                provider: "kokoro".into(),
                voice: "af_heart".into(),
                active: true,
                ..Default::default()
            },
            Persona {
                id: "research".into(),
                display_name: "Research companion".into(),
                provider: "qwen3-tts".into(),
                voice: "Ryan".into(),
                ..Default::default()
            },
        ];
        self.sessions = vec![Session {
            id: "demo-session".into(),
            summary: "Plan the desktop voice workflow".into(),
            provider: "ollama".into(),
            model: "local model".into(),
            updated_at: "Demo session".into(),
            ..Default::default()
        }];
        self.state=State{name:"Obey".into(),session_id:"demo-session".into(),recording:"off".into(),turns:vec![Turn{role:"user".into(),content:"Let’s plan the desktop voice workflow.".into(),name:"You".into(),..Default::default()},Turn{role:"assistant".into(),content:"We can start with a conversation, then open personas or settings and return to the same chat. Your microphone pauses while you browse.".into(),name:"Obey".into(),..Default::default()}],timers:demo_timers(),members:Some(crate::model::Members{everyone:true,..Default::default()}),..Default::default()};
    }
}

/// Sample timers for the preview: one with time to spare, one in its last
/// minute, and a reminder.
fn demo_timers() -> Vec<crate::model::Timer> {
    let timer =
        |id: &str, name: &str, clock: &str, fraction: f32, urgency: &str| crate::model::Timer {
            id: id.into(),
            name: name.into(),
            clock: clock.into(),
            fraction,
            urgency: urgency.into(),
            ..Default::default()
        };
    vec![
        timer("2", "PASTA", "00:48", 0.1, "soon"),
        timer("1", "TEA", "04:32", 0.45, "calm"),
        timer("3", "CALL THE VET", "3:00 PM", -1.0, "calm"),
    ]
}
