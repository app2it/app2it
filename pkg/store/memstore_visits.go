package store

import (
	"context"
	"sort"
	"time"
)

type visitKey struct {
	project, user string
	day           time.Time
}

func utcDay(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// utcDayCeil rounds t up to the next UTC midnight (t itself if it is one).
func utcDayCeil(t time.Time) time.Time {
	d := utcDay(t)
	if d.Before(t.UTC()) {
		d = d.AddDate(0, 0, 1)
	}
	return d
}

func (s *MemStore) RecordAppVisit(_ context.Context, projectID, userID string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.projects[projectID]; !ok {
		return ErrNotFound
	}
	if _, ok := s.users[userID]; !ok {
		return ErrNotFound
	}
	if s.appVisits == nil {
		s.appVisits = map[visitKey]struct{}{}
	}
	s.appVisits[visitKey{projectID, userID, utcDay(at)}] = struct{}{}
	return nil
}

func (s *MemStore) AppVisitCounts(_ context.Context, projectID string, from, to time.Time) ([]DayCount, int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	from, to = utcDay(from), utcDayCeil(to)
	perDay := map[time.Time]int{}
	people := map[string]bool{}
	for k := range s.appVisits {
		if k.project != projectID || k.day.Before(from) || !k.day.Before(to) {
			continue
		}
		perDay[k.day]++
		people[k.user] = true
	}
	out := make([]DayCount, 0, len(perDay))
	for d, n := range perDay {
		out = append(out, DayCount{Day: d, People: n})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Day.Before(out[j].Day) })
	return out, len(people), nil
}

func (s *MemStore) PruneAppVisits(_ context.Context, before time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	before = utcDay(before)
	for k := range s.appVisits {
		if k.day.Before(before) {
			delete(s.appVisits, k)
		}
	}
	return nil
}

// deleteAppVisits drops a project's visits; the caller holds s.mu.
func (s *MemStore) deleteAppVisits(projectID string) {
	for k := range s.appVisits {
		if k.project == projectID {
			delete(s.appVisits, k)
		}
	}
}

func (s *MemStore) AppVisitDistinct(_ context.Context, projectIDs []string, from, to time.Time) (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	in := map[string]bool{}
	for _, id := range projectIDs {
		in[id] = true
	}
	from, to = utcDay(from), utcDayCeil(to)
	people := map[string]bool{}
	for k := range s.appVisits {
		if in[k.project] && !k.day.Before(from) && k.day.Before(to) {
			people[k.user] = true
		}
	}
	return len(people), nil
}
