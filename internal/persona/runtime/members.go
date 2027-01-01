package personaruntime

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/discussion"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/session"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/summon"
)

// newParticipation is how a conversation nobody has changed yet starts: with
// the members Settings name and the persona that answers it.
func newParticipation(base *config.Config, personaID string) discussion.Settings {
	settings := discussion.DefaultSettings()
	if base.GroupParticipationMode != "" {
		settings.Mode = base.GroupParticipationMode
	}
	if base.CustomAgent {
		return settings
	}
	for _, id := range base.ConversationMembers {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(settings.Members, id) {
			settings.Members = append(settings.Members, id)
		}
	}
	return withMember(settings, personaID)
}

func withMember(settings discussion.Settings, id string) discussion.Settings {
	if id != "" && !settings.Includes(id) {
		settings = settings.Clone()
		settings.Members = append(settings.Members, id)
	}
	return settings
}

// inConversation reports whether a persona may be addressed, handed to or
// invited here. The one answering always is.
func (s *Selector) inConversation(id string) bool {
	return s.Participation().Includes(id) || id == s.Snapshot().PersonaID
}

func (s *Selector) absentError(id string) error {
	name := id
	if profile, err := s.opts.Catalog.Load(id); err == nil && profile.DisplayName != "" {
		name = profile.DisplayName
	}
	return &summon.AbsentTargetError{DisplayName: name}
}

// Choose selects the persona the user picked, who joins the conversation if
// they were outside it.
func (s *Selector) Choose(ctx context.Context, id string) (events.PersonaSelection, error) {
	selected, err := s.Select(ctx, id, "ui")
	if err != nil || s.Participation().Includes(selected.PersonaID) {
		return selected, err
	}
	s.transitionMu.Lock()
	defer s.transitionMu.Unlock()
	if err := s.applyParticipation(ctx, withMember(s.Participation(), selected.PersonaID)); err != nil {
		s.warnPersistence(err)
	}
	return selected, nil
}

// SetMembers chooses which personas are in this conversation; nil is every
// enabled one. The persona that is answering always stays.
func (s *Selector) SetMembers(ctx context.Context, members []string) error {
	s.transitionMu.Lock()
	defer s.transitionMu.Unlock()
	settings := s.Participation()
	settings.Members = slices.Clone(members)
	return s.applyParticipation(ctx, withMember(settings, s.Snapshot().PersonaID))
}

func (s *Selector) applyParticipation(ctx context.Context, settings discussion.Settings) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	settings, err := s.knownMembers(settings)
	if err != nil {
		return err
	}
	if err := settings.Validate(); err != nil {
		return err
	}
	if s.opts.PersistParticipation == nil {
		return errors.New("this host cannot save who is in the conversation")
	}
	if err := s.opts.PersistParticipation(settings); err != nil {
		if !session.WriteCommitted(err) {
			return err
		}
		s.warnPersistence(err)
	}
	s.EndDiscussion("superseded")
	s.groupMu.Lock()
	s.participation = settings.Clone()
	s.groupMu.Unlock()
	return nil
}

// knownMembers refuses a new member that cannot be in a conversation. One that
// was already in it stays while disabled or broken, so it is back once that is
// put right, and goes when its profile is deleted.
func (s *Selector) knownMembers(settings discussion.Settings) (discussion.Settings, error) {
	if settings.Members == nil {
		return settings, nil
	}
	before := s.Participation().Members
	known := make([]string, 0, len(settings.Members)+1)
	for _, id := range settings.Members {
		profile, err := s.opts.Catalog.Load(id)
		if slices.Contains(before, id) {
			if !errors.Is(err, fs.ErrNotExist) {
				known = append(known, id)
			}
			continue
		}
		if err != nil {
			return settings, err
		}
		if profile.Inactive {
			return settings, fmt.Errorf("%s: %w", profile.DisplayName, persona.ErrInactive)
		}
		known = append(known, id)
	}
	if len(known) == 0 {
		known = append(known, s.Snapshot().PersonaID)
	}
	settings.Members = known
	return settings, nil
}
