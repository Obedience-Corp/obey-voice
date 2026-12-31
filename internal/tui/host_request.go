package tui

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	hostRowAllow   = "allow the request"
	hostRowDecline = "do not allow the request"
	hostRowByCode  = "by code"
)

// allowedMeans is what allowing a device gives it, wherever one is allowed.
const allowedMeans = "Only for a device of yours. From it, one can do anything you can do at this computer: run commands, read and change files, use your accounts."

// answerAfter is how long a request has been shown before Enter answers it:
// one that was pressed for something else must not.
const answerAfter = time.Second

// onRequest puts the cursor on a request that has just come, and says so when
// one went without an answer from here.
func (m *hostModel) onRequest() {
	now, before := m.status.Request, m.request
	if now != nil && before != nil && now.ID == before.ID {
		return
	}
	m.request = now
	switch {
	case now != nil:
		m.at, m.asked = hostRowAllow, time.Now()
		m.say("", false)
	case before != nil && before.ID != m.answered:
		m.say(plainName(before.Name)+" no longer asks", false)
	}
}

func (m hostModel) requestRows() []setupRow {
	r := m.status.Request
	rows := []setupRow{setupHeading(plainName(r.Name) + " wants to use this computer. Does it show " + spacedDigits(r.Digits) + "?")}
	rows = append(rows, digitRows(r.Digits, m.width, m.height)...)
	return append(rows, setupText(allowedMeans),
		setupRow{key: hostRowAllow, label: "Allow", hint: "If it shows the same six digits."},
		setupRow{key: hostRowDecline, label: "Don't allow", hint: "If it shows others, or is not yours."})
}

func (m hostModel) answer(allow bool) (hostModel, tea.Cmd) {
	r := m.status.Request
	if r == nil || time.Since(m.asked) < answerAfter {
		return m, nil
	}
	m.answered = r.ID
	control, name, id := m.control, plainName(r.Name), r.ID
	if !allow {
		return m, m.do("", func(ctx context.Context) (string, error) {
			return name + " was not allowed", control.Answer(ctx, id, false)
		})
	}
	return m, m.do("allowing it…", func(ctx context.Context) (string, error) {
		return name + " is allowed, and goes on by itself", control.Answer(ctx, id, true)
	})
}

// addRows are how to add a device: what to do at it, with the code a step
// away. Where devices cannot find this computer, the code is the only way.
func (m hostModel) addRows() []setupRow {
	rows := []setupRow{setupHeading("Add a device")}
	if !m.status.Nearby {
		if m.status.NearbyProblem != "" {
			rows = append(rows, setupRow{label: m.status.NearbyProblem, mark: warningStyle, indent: 1})
		}
		return append(rows, m.codeRows()...)
	}
	rows = append(rows, setupText("On your other device, open Obey Voice and choose Connect to another computer. It finds "+plainName(m.status.Name)+" by itself, and then asks here. Keep this screen open until it does."))
	if m.byCode {
		return append(rows, m.codeRows()...)
	}
	return append(rows, setupRow{key: hostRowByCode, label: "Use a code to scan or type instead", hint: "For a device on another network, or one that does not find this computer."})
}
