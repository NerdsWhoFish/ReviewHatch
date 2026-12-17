package review

import (
	"slices"
	"strings"

	bolt "go.etcd.io/bbolt"
)

func (s *Service) sessionThreadKey(session Session) string {
	if (session.Agent == "codex" || session.Agent == "claude") && s.sessionAuthorized(session) {
		return session.Agent + "\x00" + session.NativeID
	}
	return session.ID
}

func (s *Service) threadSessions(tx *bolt.Tx, session Session) ([]Session, error) {
	key := s.sessionThreadKey(session)
	if key == session.ID {
		return []Session{session}, nil
	}
	var group []Session
	err := each(tx, sessions, func(peer Session) error {
		if peer.Agent == session.Agent && peer.NativeID == session.NativeID && s.sessionThreadKey(peer) == key {
			group = append(group, peer)
		}
		return nil
	})
	return group, err
}

func compareSessionAge(a, b Session) int {
	if order := a.CreatedAt.Compare(b.CreatedAt); order != 0 {
		return order
	}
	return strings.Compare(a.ID, b.ID)
}

func threadMode(group []Session) string {
	if slices.ContainsFunc(group, func(session Session) bool { return session.Mode == Blocking }) {
		return Blocking
	}
	return NonBlocking
}

type inboxMembership struct {
	primary   string
	directory string
	thread    string
}

func (s *Service) inboxThreads(records []Session, tasks map[string][]Task) ([]Session, map[string]inboxMembership, map[string]bool) {
	groups := make(map[string][]Session)
	for _, session := range records {
		key := s.sessionThreadKey(session)
		groups[key] = append(groups[key], session)
	}
	visible := make([]Session, 0, len(groups))
	membership := make(map[string]inboxMembership, len(records))
	activity := make(map[string]bool, len(groups))
	for key, group := range groups {
		slices.SortFunc(group, compareSessionAge)
		primary := group[0]
		primary.Mode = threadMode(group)
		primary.Hidden = true
		for _, session := range group {
			member := inboxMembership{primary: primary.ID, thread: key}
			if session.Root != primary.Root {
				member.directory = session.Root
			}
			membership[session.ID] = member
			primary.Hidden = primary.Hidden && session.Hidden
			if primary.ExplicitName == "" {
				primary.ExplicitName = session.ExplicitName
			}
			if primary.NativeTitle == "" {
				primary.NativeTitle = session.NativeTitle
			}
			if session.QuestionActivity || (!session.Hidden && (session.Started || session.Description != "")) {
				activity[primary.ID] = true
			}
		}
		if checklist := tasks[key]; len(checklist) != 0 {
			activity[primary.ID] = true
			if !primary.Hidden {
				primary.Tasks = checklist
			}
		}
		visible = append(visible, primary.public())
	}
	slices.SortFunc(visible, func(a, b Session) int { return strings.Compare(a.ID, b.ID) })
	return visible, membership, activity
}
