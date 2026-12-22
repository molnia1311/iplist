package server

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// Source fetches the IPv4 prefixes of the allowlists it serves.
type Source interface {
	// Name identifies the source, and comes first in the name of its lists:
	// the list "github" of the source "github" is "github:github".
	Name() string
	// Lists names the lists the source serves before anything was fetched.
	// Each of them answers 503 from the start, where a list the server has
	// never seen answers 404. A source that learns its lists by fetching
	// returns nil.
	Lists() []string
	// Fetch returns IPv4 CIDR prefixes by list name. A failed fetch leaves the
	// lists as they were.
	Fetch(ctx context.Context) (map[string][]string, error)
}

// listKey is how a list is named in the store and in the metrics. The list's
// name ignores case, so that a tag is spelled the same way in a path and in
// what its source returned.
func listKey(source, list string) string { return source + ":" + strings.ToLower(list) }

// pathOf is the route a list is served at. The one list of GitHub is served
// at /github, without the list's name.
func pathOf(key string) string {
	source, list, _ := strings.Cut(key, ":")
	if list == source {
		return "/" + source
	}
	return "/" + source + "/" + list
}

// store holds the allowlists fetched so far, by key. A refresh replaces a
// list whole; a failed one leaves it as it was and records the error. The
// lock is held only to read or write the map, never while a source is fetched,
// so a slow source does not hold up a request.
type store struct {
	mu    sync.RWMutex
	lists map[string]*allowlist
}

type allowlist struct {
	prefixes    []string
	lastSuccess time.Time
	lastError   error
}

// newStore makes a store that holds the lists the sources name, empty.
func newStore(sources []Source) *store {
	s := &store{lists: map[string]*allowlist{}}
	for _, src := range sources {
		for _, name := range src.Lists() {
			s.lists[listKey(src.Name(), name)] = &allowlist{}
		}
	}
	return s
}

// get returns a copy of a list. The copy is safe to read outside the lock: a
// refresh replaces a list's prefixes instead of changing them.
func (s *store) get(key string) (allowlist, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.lists[key]
	if !ok {
		return allowlist{}, false
	}
	return *a, true
}

// stored is one list that replace kept.
type stored struct {
	key      string
	prefixes int
}

// replace keeps what a source fetched, with the time of the fetch, and returns
// each list it kept. A list the source named before it was ever fetched, and
// did not return now, is dropped: the source does not serve it, so from here
// on it answers 404 instead of 503 for good. A list that was fetched before is
// kept, whatever this fetch returned.
func (s *store) replace(source string, fetched map[string][]string, at time.Time) []stored {
	s.mu.Lock()
	defer s.mu.Unlock()
	returned := make(map[string]bool, len(fetched))
	for name := range fetched {
		returned[listKey(source, name)] = true
	}
	prefix := source + ":"
	for key, a := range s.lists {
		if a.lastSuccess.IsZero() && !returned[key] && strings.HasPrefix(key, prefix) {
			delete(s.lists, key)
		}
	}
	kept := make([]stored, 0, len(fetched))
	for name, prefixes := range fetched {
		key := listKey(source, name)
		s.lists[key] = &allowlist{prefixes: prefixes, lastSuccess: at}
		kept = append(kept, stored{key: key, prefixes: len(prefixes)})
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].key < kept[j].key })
	return kept
}

// failed records err against every list of the source, and returns their keys.
func (s *store) failed(source string, err error) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	prefix := source + ":"
	var keys []string
	for key, a := range s.lists {
		if strings.HasPrefix(key, prefix) {
			a.lastError = err
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

// keys returns every list, sorted.
func (s *store) keys() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	keys := make([]string, 0, len(s.lists))
	for key := range s.lists {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// ages returns, for every list fetched successfully at least once, how long
// ago that was.
func (s *store) ages(now time.Time) map[string]time.Duration {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ages := make(map[string]time.Duration, len(s.lists))
	for key, a := range s.lists {
		if !a.lastSuccess.IsZero() {
			ages[key] = now.Sub(a.lastSuccess)
		}
	}
	return ages
}

// serveList writes a list's prefixes, one per line. A list that was never
// fetched successfully answers 503 with why.
func (s *Server) serveList(w http.ResponseWriter, r *http.Request, key string) {
	a, ok := s.lists.get(key)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if a.lastSuccess.IsZero() {
		msg := "allowlist not yet available"
		if a.lastError != nil {
			msg = "allowlist unavailable: " + a.lastError.Error()
		}
		http.Error(w, msg, http.StatusServiceUnavailable)
		return
	}
	writeText(w, strings.Join(a.prefixes, "\n")+"\n")
}

// handleIndex lists the routes, with a path per allowlist there is.
func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	paths := []string{"/healthz", "/readyz"}
	for _, key := range s.lists.keys() {
		paths = append(paths, pathOf(key))
	}
	sort.Strings(paths)

	var b strings.Builder
	b.WriteString("iplist allowlist server\n\nendpoints:\n")
	for _, p := range paths {
		b.WriteString("  GET " + p + "\n")
	}
	writeText(w, b.String())
}

// handleReady answers 200 once every source has been fetched once.
func (s *Server) handleReady(w http.ResponseWriter, _ *http.Request) {
	if !s.ready.Load() {
		http.Error(w, "allowlists are being fetched", http.StatusServiceUnavailable)
		return
	}
	writeText(w, "ready\n")
}
