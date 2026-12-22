package tui

// DiagnosticsToLog sends what the audio system and native libraries print to
// DiagnosticsLogPath until restore is called, for a program of the caller's
// own that is about to own the terminal.
func DiagnosticsToLog() (restore func() error, err error) {
	return redirectNativeDiagnostics(DiagnosticsLogPath())
}
