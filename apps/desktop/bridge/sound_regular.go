//go:build !desktopfixture

package main

import (
	engine "github.com/Obedience-Corp/obey-voice/cmd/obey-voice/cmd"
	"github.com/Obedience-Corp/obey-voice/internal/connect/window"
)

func connectSound() (window.Sound, error) { return engine.ConnectSound("", "") }
