//! Rows with a name's own colour and a switch, in rounded groups.
use super::palette;
use eframe::egui::{self, Color32, FontId, Pos2, Rect, Stroke, StrokeKind, pos2, vec2};
use eframe::egui::{epaint::text::VariationCoords, text::LayoutJob, text::TextFormat};

pub const ROW: f32 = 50.;

/// Amber, orange, violet, green, pink, lime, blue and cyan. Not red, which is for what went wrong.
const DARK: [u32; 8] = [
    0xF5C15C, 0xFF9F6B, 0xB794FF, 0x5FD99A, 0xF78FC8, 0xB5D86A, 0x7FAEFF, 0x56D9F5,
];
const LIGHT: [u32; 8] = [
    0x8A6100, 0xB4501A, 0x7443CF, 0x1B7F4B, 0xB8327F, 0x56780F, 0x2C62CC, 0x0B7A99,
];

/// Which of the colours is a name's. The personas that come with Obey Voice all differ.
fn place(name: &str) -> usize {
    let sum = |n: u64, b: u8| n.wrapping_mul(257).wrapping_add(b.into());
    (name.bytes().fold(0, sum) >> 7) as usize % DARK.len()
}

/// A name's own colour, the same every time.
pub fn name_color(ui: &egui::Ui, name: &str) -> Color32 {
    let all = if ui.visuals().dark_mode { DARK } else { LIGHT };
    let [_, r, g, b] = all[place(name)].to_be_bytes();
    Color32::from_rgb(r, g, b)
}

/// One line, cut off at `width`.
pub fn line(ui: &egui::Ui, text: &str, size: f32, weight: f32, width: f32) -> LaidOut {
    let format = TextFormat {
        font_id: FontId::proportional(size),
        color: Color32::PLACEHOLDER,
        coords: VariationCoords::new([(b"wght", weight)]),
        ..Default::default()
    };
    let mut job = LayoutJob::single_section(text.to_owned(), format);
    job.wrap = egui::text::TextWrapping::truncate_at_width(width);
    LaidOut(ui.painter().layout_job(job))
}

pub struct LaidOut(std::sync::Arc<egui::Galley>);

impl LaidOut {
    pub fn width(&self) -> f32 {
        self.0.size().x
    }
    /// Draws it with its left end, half way up, at `at`.
    pub fn put(self, ui: &egui::Ui, at: Pos2, color: Color32) {
        let top = at - vec2(0., self.0.size().y / 2.);
        ui.painter().galley(top, self.0, color);
    }
}

/// A circle in a name's colour with its first letter.
pub fn badge(ui: &egui::Ui, at: Pos2, radius: f32, name: &str, strength: f32) {
    let color = name_color(ui, name);
    let back = if ui.visuals().dark_mode {
        Color32::from_rgb(24, 28, 40)
    } else {
        Color32::from_rgb(250, 251, 255)
    };
    ui.painter().circle_filled(at, radius, back);
    ui.painter()
        .circle_filled(at, radius, color.gamma_multiply(0.2 * strength));
    let letter: String = name.chars().take(1).flat_map(char::to_uppercase).collect();
    let g = line(ui, &letter, radius * 0.9, 650., 60.);
    let left = at.x - g.width() / 2.;
    g.put(ui, pos2(left, at.y), color.gamma_multiply(strength));
}

/// Two people, for everyone.
pub fn people(ui: &egui::Ui, at: Pos2, color: Color32) {
    let s = Stroke::new(1.6, color);
    let arc = |middle: Pos2, r: egui::Vec2, from: f32, to: f32| {
        let point = |i: i32| {
            let a = (from + (to - from) * i as f32 / 16.).to_radians();
            middle + vec2(a.cos() * r.x, a.sin() * r.y)
        };
        ui.painter().line((0..=16).map(point).collect(), s);
    };
    ui.painter().circle_stroke(at + vec2(-3., -4.), 3.6, s);
    arc(at + vec2(-3., 8.), vec2(6.5, 6.), 180., 360.);
    arc(at + vec2(4.5, -4.), vec2(3.6, 3.6), -75., 75.);
    arc(at + vec2(5., 8.), vec2(5.5, 6.), -65., 0.);
}

/// A switch with its right end at `right`.
pub fn switch(ui: &egui::Ui, id: egui::Id, right: Pos2, on: bool) {
    let r = Rect::from_min_size(right - vec2(40., 12.), vec2(40., 24.));
    let t = ui.ctx().animate_bool(id, on);
    let c = palette(ui.visuals().dark_mode);
    let (off, knob) = if ui.visuals().dark_mode {
        (Color32::from_rgb(52, 59, 78), Color32::from_rgb(20, 24, 36))
    } else {
        (Color32::from_rgb(203, 209, 224), Color32::WHITE)
    };
    ui.painter()
        .rect_filled(r, 12., off.lerp_to_gamma(c.accent, t));
    let x = egui::lerp(r.left() + 12.0..=r.right() - 12., t);
    let light = Color32::WHITE.lerp_to_gamma(knob, t);
    ui.painter().circle_filled(pos2(x, r.center().y), 9., light);
}

/// A rounded group of `count` rows with lines between them.
pub fn group(ui: &mut egui::Ui, count: usize, mut add: impl FnMut(&mut egui::Ui, usize, Rect)) {
    let size = vec2(ui.available_width(), ROW * count as f32);
    let (all, _) = ui.allocate_exact_size(size, egui::Sense::hover());
    let dark = ui.visuals().dark_mode;
    let (fill, edge) = if dark {
        (Color32::from_rgb(33, 38, 53), Color32::from_rgb(47, 53, 72))
    } else {
        (Color32::WHITE, Color32::from_rgb(223, 227, 239))
    };
    let edge = Stroke::new(1., edge);
    ui.painter().rect(all, 14., fill, edge, StrokeKind::Inside);
    for n in 0..count {
        let top = all.top() + ROW * n as f32;
        let r = Rect::from_min_size(pos2(all.left(), top), vec2(all.width(), ROW));
        if !ui.is_rect_visible(r) {
            continue;
        }
        add(ui, n, r);
        if n + 1 < count {
            ui.painter()
                .hline(r.left() + 58.0..=r.right() - 1., r.bottom(), edge);
        }
    }
}

/// Where a row lights up under the pointer, with the group's round ends.
pub fn light_up(ui: &egui::Ui, r: Rect, n: usize, count: usize) {
    let (top, bottom) = (
        if n == 0 { 13 } else { 0 },
        if n + 1 == count { 13 } else { 0 },
    );
    let corners = egui::CornerRadius {
        nw: top,
        ne: top,
        sw: bottom,
        se: bottom,
    };
    let c = palette(ui.visuals().dark_mode);
    ui.painter()
        .rect_filled(r.shrink(1.), corners, c.accent.gamma_multiply(0.07));
}

#[cfg(test)]
mod tests {
    use super::place;

    #[test]
    fn the_personas_that_come_with_it_differ() {
        let names = [
            "Obey", "Jarvis", "Veronica", "Samantha", "Santa", "Milo", "Dylan",
        ];
        let places: std::collections::HashSet<_> = names.iter().map(|n| place(n)).collect();
        assert_eq!(places.len(), names.len());
    }
}
