package tui

import (
	"os"
	"strings"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/Obedience-Corp/obey-voice/internal/tui/anim"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// Brand palette. Hex values paint as truecolor on modern terminals; under
// OBEY_VOICE_COLOR_PROFILE=ansi (VHS) lipgloss maps them onto bright 16-color
// slots that the termcast theme colors vividly (cyan/amber/purple/green).
//
// These are Obey Voice's colours. A product with its own palette replaces
// them through applyPalette before any screen is built.
var (
	colorBg      = lipgloss.Color("#0d0d11")
	colorRaised  = lipgloss.Color("#16161a")
	colorAccent  = lipgloss.Color("#8BE9FD") // cyan  → bright cyan
	colorUser    = lipgloss.Color("#57A6FF") // blue  → bright blue
	colorAgent   = lipgloss.Color("#50FA7B") // green → bright green
	colorDim     = lipgloss.Color("#6B7280") // muted gray
	colorNormal  = lipgloss.Color("#F8F8F2") // near-white
	colorStatus  = lipgloss.Color("#50FA7B") // bright green
	colorError   = lipgloss.Color("#FF5F57") // red
	colorSelect  = lipgloss.Color("#FF79C6") // pink  → bright magenta
	colorHearing = lipgloss.Color("#FEBC2E") // amber → bright yellow
	colorSpeak   = lipgloss.Color("#BD93F9") // purple → bright magenta
	colorThink   = lipgloss.Color("#A4F0FF") // ice cyan

	// speakerColors gives diarized speakers a stable visual identity. The first
	// six map cleanly to distinct bright ANSI colors for VHS and limited
	// terminals; larger meetings cycle predictably.
	speakerColors []lipgloss.Color

	// productPalette is set while a product's own palette is in force. The
	// few places that paint with bright ANSI slots for Obey Voice's recorded
	// demos use the palette's colours instead.
	productPalette bool
)

// ApplyProductPalette paints the terminal screens in the running product's
// colours. Call it once the product is known and before a screen is built.
func ApplyProductPalette() { applyPalette(config.CurrentProduct().Palette) }

// applyPalette puts a product's colours in force and rebuilds every style
// from them. Styles are package values built once, so it runs before any
// screen is built; an empty palette is Obey Voice's look.
func applyPalette(p config.Palette) {
	set := func(dst *lipgloss.Color, obeyVoice, product string) {
		*dst = lipgloss.Color(obeyVoice)
		if product != "" {
			*dst = lipgloss.Color(product)
		}
	}
	set(&colorBg, "#0d0d11", p.Background)
	set(&colorRaised, "#16161a", p.Raised)
	set(&colorAccent, "#8BE9FD", p.Accent)
	set(&colorUser, "#57A6FF", p.User)
	set(&colorAgent, "#50FA7B", p.Agent)
	set(&colorDim, "#6B7280", p.Dim)
	set(&colorNormal, "#F8F8F2", p.Text)
	set(&colorStatus, "#50FA7B", p.Status)
	set(&colorError, "#FF5F57", p.Error)
	set(&colorSelect, "#FF79C6", p.Select)
	set(&colorHearing, "#FEBC2E", p.Hearing)
	set(&colorSpeak, "#BD93F9", p.Speaking)
	set(&colorThink, "#A4F0FF", p.Thinking)
	productPalette = !p.IsZero()
	buildStyles()
}

func init() {
	// Package init runs before Run(); force a real profile early so package-
	// level styles never render under a monochrome detection.
	forceTUIColorProfile()
	buildStyles()
}

// forceTUIColorProfile ensures lipgloss emits real color sequences even when
// the host terminal (or a recorder like VHS/ttyd) reports a weak capability.
// Mirrors festival: pin dark bg + truecolor so OSC 11 / DSR never leaves us
// stuck on an Ascii profile with zero SGR output.
//
// CLICOLOR_FORCE / OBEY_VOICE_COLOR_PROFILE override NO_COLOR so demos can still
// paint when the parent agent shell exported NO_COLOR=1.
func forceTUIColorProfile() {
	force := (os.Getenv("CLICOLOR_FORCE") != "" && os.Getenv("CLICOLOR_FORCE") != "0") ||
		(os.Getenv("FORCE_COLOR") != "" && os.Getenv("FORCE_COLOR") != "0") ||
		os.Getenv("OBEY_VOICE_COLOR_PROFILE") != ""
	if os.Getenv("NO_COLOR") != "" && !force {
		return
	}
	// Never block on OSC background queries under bare PTYs.
	lipgloss.SetHasDarkBackground(true)

	// Explicit override for demos/CI.
	switch strings.ToLower(strings.TrimSpace(os.Getenv("OBEY_VOICE_COLOR_PROFILE"))) {
	case "truecolor", "24bit", "true":
		lipgloss.SetColorProfile(termenv.TrueColor)
		return
	case "ansi256", "256":
		lipgloss.SetColorProfile(termenv.ANSI256)
		return
	case "ansi", "16":
		lipgloss.SetColorProfile(termenv.ANSI)
		return
	case "ascii", "mono":
		lipgloss.SetColorProfile(termenv.Ascii)
		return
	}
	// Prefer truecolor when forced or advertised; otherwise still avoid Ascii.
	if force ||
		os.Getenv("COLORTERM") == "truecolor" ||
		os.Getenv("COLORTERM") == "24bit" {
		lipgloss.SetColorProfile(termenv.TrueColor)
		return
	}
	// Default for interactive TTY: truecolor when the profile looks monochrome.
	if lipgloss.ColorProfile() == termenv.Ascii {
		lipgloss.SetColorProfile(termenv.TrueColor)
	}
}

var (
	titleStyle              lipgloss.Style
	headerStyle             lipgloss.Style
	subtitleStyle           lipgloss.Style
	selectedStyle           lipgloss.Style
	normalStyle             lipgloss.Style
	dimStyle                lipgloss.Style
	selectionStyle          lipgloss.Style
	statusStyle             lipgloss.Style
	errorStyle              lipgloss.Style
	warningStyle            lipgloss.Style
	userStyle               lipgloss.Style
	agentStyle              lipgloss.Style
	hearingStyle            lipgloss.Style
	speakStyle              lipgloss.Style
	thinkStyle              lipgloss.Style
	thinkLabelStyle         lipgloss.Style
	thinkBodyStyle          lipgloss.Style
	chipStyle               lipgloss.Style
	metaStyle               lipgloss.Style
	placeholderKnownStyle   lipgloss.Style
	placeholderUnknownStyle lipgloss.Style
	chipMutedStyle          lipgloss.Style
	codeBlockStyle          lipgloss.Style
	codeFenceStyle          lipgloss.Style
	userBubbleStyle         lipgloss.Style
	agentBubbleStyle        lipgloss.Style
)

// buildStyles rebuilds every package-level style from the colours in force.
func buildStyles() {
	speakerColors = []lipgloss.Color{
		colorUser,
		colorAgent,
		colorSelect,
		colorHearing,
		colorSpeak,
		colorAccent,
	}

	titleStyle = lipgloss.NewStyle().
		Bold(true).
		Foreground(colorAccent).
		MarginBottom(1)

	// headerStyle is titleStyle without the margin, for single-line headers.
	headerStyle = lipgloss.NewStyle().
		Bold(true).
		Foreground(colorAccent)

	subtitleStyle = lipgloss.NewStyle().
		Foreground(colorDim)

	selectedStyle = lipgloss.NewStyle().
		Foreground(colorSelect).
		Bold(true)

	normalStyle = lipgloss.NewStyle().
		Foreground(colorNormal)

	dimStyle = lipgloss.NewStyle().
		Foreground(colorDim)

	// selectionStyle paints vim visual-mode selections; colorDim maps onto
	// bright black under the 16-color VHS profile, so it stays visible there.
	selectionStyle = lipgloss.NewStyle().
		Background(colorDim).
		Foreground(colorBg)

	statusStyle = lipgloss.NewStyle().
		Foreground(colorStatus)

	errorStyle = lipgloss.NewStyle().
		Foreground(colorError)

	// warningStyle is amber callout text (limited modes, soft failures).
	warningStyle = lipgloss.NewStyle().
		Foreground(colorHearing)

	userStyle = lipgloss.NewStyle().
		Foreground(colorUser).
		Bold(true)

	agentStyle = lipgloss.NewStyle().
		Foreground(colorAgent).
		Bold(true)

	hearingStyle = lipgloss.NewStyle().
		Foreground(colorHearing).
		Bold(true)

	speakStyle = lipgloss.NewStyle().
		Foreground(colorSpeak).
		Bold(true)

	thinkStyle = lipgloss.NewStyle().
		Foreground(colorThink)

	thinkLabelStyle = lipgloss.NewStyle().
		Foreground(colorThink).
		Italic(true)

	thinkBodyStyle = lipgloss.NewStyle().
		Foreground(colorDim).
		Italic(true)

	chipStyle = lipgloss.NewStyle().
		Foreground(colorBg).
		Background(colorAccent).
		Bold(true).
		Padding(0, 1)

	metaStyle = lipgloss.NewStyle().
		Foreground(colorUser)

	// placeholderKnownStyle paints complete {agent_name}-style tokens in the
	// persona prompt editor. Unknown {tokens} use the error color.
	placeholderKnownStyle = lipgloss.NewStyle().
		Foreground(colorAccent).
		Bold(true)

	placeholderUnknownStyle = lipgloss.NewStyle().
		Foreground(colorError).
		Bold(true)

	chipMutedStyle = lipgloss.NewStyle().
		Foreground(colorDim).
		Background(colorRaised).
		Padding(0, 1)

	// codeBlockStyle paints the body of a fenced block. The voice gate keeps
	// this text out of speech, so the bubble is where the user reads and
	// copies it (send-code-blocks-and-paths-20261204-223706).
	codeBlockStyle = lipgloss.NewStyle().
		Foreground(colorAccent).
		Background(colorRaised)

	// codeFenceStyle dims the ``` markers: they delimit the block for copy
	// fidelity but are not content the reader needs highlighted.
	codeFenceStyle = lipgloss.NewStyle().
		Foreground(colorDim)

	userBubbleStyle = lipgloss.NewStyle().
		Border(lipgloss.Border{Left: "┃", Top: " ", Bottom: " ", Right: " "}).
		BorderForeground(colorUser).
		Foreground(colorNormal).
		PaddingLeft(1)

	agentBubbleStyle = lipgloss.NewStyle().
		Border(lipgloss.Border{Left: "┃", Top: " ", Bottom: " ", Right: " "}).
		BorderForeground(colorAgent).
		Foreground(colorNormal).
		PaddingLeft(1)

	buildSettingsStyles()
	buildTimerStyles()
	buildWorkerStyles()
}

// paintComposer gives the message box a product's colours. Obey Voice keeps
// the text area's own look, which paints with the terminal's numbered slots.
func paintComposer(input *textarea.Model) {
	if !productPalette {
		return
	}
	for _, style := range []*textarea.Style{&input.FocusedStyle, &input.BlurredStyle} {
		style.Base = lipgloss.NewStyle()
		style.Text = normalStyle
		style.CursorLine = normalStyle
		style.Placeholder = dimStyle
		style.Prompt = lipgloss.NewStyle().Foreground(colorAccent)
		style.EndOfBuffer = dimStyle
		style.LineNumber = dimStyle
		style.CursorLineNumber = dimStyle
	}
	input.BlurredStyle.Prompt = dimStyle
	input.Cursor.Style = lipgloss.NewStyle().Foreground(colorAccent)
	input.Cursor.TextStyle = normalStyle
}

// voiceAnimStyles is the shared EQ palette for conversation and meeting TUIs.
// Bright ANSI indices so VHS/termcast themes paint vividly.
func voiceAnimStyles() anim.Styles {
	if productPalette {
		bold := func(c lipgloss.Color) lipgloss.Style { return lipgloss.NewStyle().Foreground(c).Bold(true) }
		return anim.Styles{
			Tip:     bold(colorAccent),
			Mid:     bold(colorSpeak),
			Core:    lipgloss.NewStyle().Foreground(colorDim),
			Muted:   dimStyle,
			Label:   bold(colorAccent),
			Error:   errorStyle,
			Accent:  bold(colorAccent),
			Hearing: bold(colorHearing),
			Speak:   bold(colorSpeak),
			Think:   bold(colorThink),
			Border:  lipgloss.NewStyle().Foreground(colorAccent),
			Badge:   chipStyle,
		}
	}
	return anim.Styles{
		Tip:     lipgloss.NewStyle().Foreground(lipgloss.Color("14")).Bold(true),
		Mid:     lipgloss.NewStyle().Foreground(lipgloss.Color("12")).Bold(true),
		Core:    lipgloss.NewStyle().Foreground(lipgloss.Color("8")),
		Muted:   dimStyle,
		Label:   lipgloss.NewStyle().Foreground(lipgloss.Color("14")).Bold(true),
		Error:   errorStyle,
		Accent:  lipgloss.NewStyle().Foreground(lipgloss.Color("14")).Bold(true),
		Hearing: lipgloss.NewStyle().Foreground(lipgloss.Color("11")).Bold(true),
		Speak:   lipgloss.NewStyle().Foreground(lipgloss.Color("13")).Bold(true),
		Think:   lipgloss.NewStyle().Foreground(lipgloss.Color("12")).Bold(true),
		Border:  lipgloss.NewStyle().Foreground(lipgloss.Color("14")),
		Badge:   chipStyle,
	}
}
