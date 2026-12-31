//go:build !unix

package audiocpp

import (
	"context"
	"errors"
	"os"
	"time"
)

const usersFile = "users"

var errUnsupported = errors.New("audio.cpp does not run on this system yet")

// Join is not available here.
func Join(context.Context, string, string, time.Duration, func(context.Context) (Options, error)) (*Server, error) {
	return nil, errUnsupported
}

// Turn is not available here.
func (s *Server) Turn(context.Context, bool) (context.Context, func(), error) {
	return nil, nil, errUnsupported
}

// Yielded reports false: there is nothing to share.
func Yielded(context.Context) bool { return false }

func hold(*os.File, time.Duration) {}

func ended(string) bool { return true }

func makeUsers(string) (read, write *os.File, err error) { return nil, nil, errUnsupported }
