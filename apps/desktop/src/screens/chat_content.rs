//! Replies arrive with the model's own markdown, fences and all — the
//! pipeline keeps them so the user can read and copy the code the voice gate
//! never speaks. This splits a reply into prose and fenced regions and draws
//! code as its own block instead of raw ``` mixed into the caption
//! (send-code-blocks-and-paths-20261204-223706).

use eframe::egui::{self, Color32, RichText};

/// One contiguous stretch of a reply. Code keeps its ``` markers: they are
/// part of what the user copies, and the frame around them is the display.
#[derive(Debug)]
pub(crate) enum ContentPart {
    Prose(String),
    Code(String),
}

/// split_content partitions content on fenced-block boundaries. The rules
/// mirror the pipeline's voice gate: a line with an odd count of ``` opens or
/// closes a region, an even count is an inline span. Concatenating the parts
/// reproduces content exactly, so nothing the model wrote is dropped.
pub(crate) fn split_content(content: &str) -> Vec<ContentPart> {
    if !content.contains("```") {
        return vec![ContentPart::Prose(content.to_string())];
    }
    let mut parts: Vec<ContentPart> = Vec::new();
    let mut prose = String::new();
    let mut code = String::new();
    let mut in_fence = false;
    for line in content.split_inclusive('\n') {
        if line.contains("```") {
            if !prose.is_empty() {
                parts.push(ContentPart::Prose(std::mem::take(&mut prose)));
            }
            let markers = line.matches("```").count();
            if markers % 2 == 1 {
                code.push_str(line);
                in_fence = !in_fence;
                if !in_fence {
                    parts.push(ContentPart::Code(std::mem::take(&mut code)));
                }
            } else if in_fence {
                // Literal ``` inside an open block: still the block's text.
                code.push_str(line);
            } else {
                // A one-line inline span is its own block.
                parts.push(ContentPart::Code(line.to_string()));
            }
            continue;
        }
        if in_fence {
            code.push_str(line);
        } else {
            prose.push_str(line);
        }
    }
    if !code.is_empty() {
        parts.push(ContentPart::Code(code));
    }
    if !prose.is_empty() {
        parts.push(ContentPart::Prose(prose));
    }
    parts
}

/// show_content paints each part. Prose stays one selectable label, so
/// drag-selection across a whole ordinary reply keeps working; code becomes a
/// framed monospace block — the chat equivalent of a picture below its
/// caption.
pub(crate) fn show_content(ui: &mut egui::Ui, parts: &[ContentPart]) {
    for part in parts {
        match part {
            ContentPart::Prose(text) => {
                // The separator newline belongs between stacked parts; parts
                // already render as their own rows.
                let text = text.strip_suffix('\n').unwrap_or(text);
                ui.add(egui::Label::new(text).wrap().selectable(true));
            }
            ContentPart::Code(text) => {
                let text = text.strip_suffix('\n').unwrap_or(text);
                egui::Frame::new()
                    .fill(code_fill(ui))
                    .inner_margin(8)
                    .corner_radius(6)
                    .show(ui, |ui| {
                        ui.add(
                            egui::Label::new(RichText::new(text).monospace())
                                .wrap()
                                .selectable(true),
                        );
                    });
            }
        }
    }
}

/// code_fill is a subtle panel tint that reads in both modes: the palette has
/// no dedicated code surface, and a fixed colour vanishes against the card in
/// one mode or the other.
fn code_fill(ui: &egui::Ui) -> Color32 {
    if ui.visuals().dark_mode {
        Color32::from_white_alpha(20)
    } else {
        Color32::from_black_alpha(16)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn joined(parts: &[ContentPart]) -> String {
        parts
            .iter()
            .map(|part| match part {
                ContentPart::Prose(text) | ContentPart::Code(text) => text.as_str(),
            })
            .collect()
    }

    #[test]
    fn plain_reply_is_one_prose_part() {
        let parts = split_content("Sure thing.");
        assert!(matches!(parts.as_slice(), [ContentPart::Prose(text)] if text == "Sure thing."));
    }

    #[test]
    fn fenced_reply_splits_caption_from_code() {
        let parts = split_content("Here is the fix.\n```go\nfmt.Println(apiKey)\n```\nDone.");
        let kinds: Vec<bool> = parts
            .iter()
            .map(|part| matches!(part, ContentPart::Code(_)))
            .collect();
        assert_eq!(kinds, vec![false, true, false]);
        match &parts[1] {
            ContentPart::Code(text) => {
                assert_eq!(text, "```go\nfmt.Println(apiKey)\n```\n")
            }
            other => panic!("middle part should be code, got {other:?}"),
        }
    }

    #[test]
    fn open_fence_stays_code_at_the_end_of_a_streaming_reply() {
        let parts = split_content("Sure.\n```go\nfmt.Println(");
        match parts.last() {
            Some(ContentPart::Code(text)) => assert_eq!(text, "```go\nfmt.Println("),
            other => panic!("expected an open code part, got {other:?}"),
        }
    }

    #[test]
    fn inline_span_lines_keep_their_order_around_prose() {
        let parts = split_content("before\nuse ```x``` here\nafter");
        let kinds: Vec<bool> = parts
            .iter()
            .map(|part| matches!(part, ContentPart::Code(_)))
            .collect();
        assert_eq!(kinds, vec![false, true, false]);
    }

    #[test]
    fn parts_rejoin_into_the_original_reply() {
        for content in [
            "",
            "no code here",
            "a\n```go\ncode\n```\nb",
            "```go\nunterminated",
            "before\nuse ```x``` here\nafter",
            "```one\n```two\n```three",
        ] {
            assert_eq!(
                joined(&split_content(content)),
                content,
                "round trip {content:?}"
            );
        }
    }
}
