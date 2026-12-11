package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
)

var (
	repoComponent = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*$`)
	tagName       = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	repoGlob      = regexp.MustCompile(`^[a-z0-9._*?-]+$`)
	tagGlob       = regexp.MustCompile(`^[A-Za-z0-9._*?-]+$`)
)

func ValidRepository(s string) bool {
	if len(s) == 0 || len(s) > 255 {
		return false
	}
	for _, part := range strings.Split(s, "/") {
		if !repoComponent.MatchString(part) {
			return false
		}
	}
	return true
}

func ValidTag(s string) bool { return tagName.MatchString(s) }

func validPrefix(s string) bool {
	return s == "" || (strings.HasSuffix(s, "/") && ValidRepository(strings.TrimSuffix(s, "/")))
}

func validGlob(g string, repository bool) bool {
	if !repository {
		return len(g) <= 128 && tagGlob.MatchString(g) && !strings.Contains(g, "**")
	}
	if len(g) > 255 {
		return false
	}
	for _, p := range strings.Split(g, "/") {
		if p == "**" {
			continue
		}
		if !repoGlob.MatchString(p) || strings.Contains(p, "**") || (!strings.ContainsAny(p, "*?") && !repoComponent.MatchString(p)) {
			return false
		}
	}
	return true
}

// An entire ** segment can consume either zero segments or one segment and stay active.
func matchRepository(glob, repo string) bool {
	parts := strings.Split(repo, "/")
	reachable := make([]bool, len(parts)+1)
	reachable[0] = true
	for _, g := range strings.Split(glob, "/") {
		if g == "**" {
			for i := 1; i < len(reachable); i++ {
				reachable[i] = reachable[i] || reachable[i-1]
			}
			continue
		}
		for i := len(parts); i > 0; i-- {
			ok, _ := path.Match(g, parts[i-1])
			reachable[i] = reachable[i-1] && ok
		}
		reachable[0] = false
	}
	return reachable[len(parts)]
}

func anyGlob(globs []string, s string, repo bool) bool {
	for _, g := range globs {
		if repo {
			if matchRepository(g, s) {
				return true
			}
		} else {
			if ok, _ := path.Match(g, s); ok {
				return true
			}
		}
	}
	return false
}

func Matches(c *Config, source, repo, tag string) ([]Match, error) {
	if !ValidRepository(repo) || !ValidTag(tag) {
		return nil, errors.New("invalid source repository or tag")
	}
	type key struct{ target, repo string }
	matches := map[key]map[string]bool{}
	for _, p := range c.Policies {
		if !p.Enabled || p.Source != source || !anyGlob(p.Repositories, repo, true) || anyGlob(p.Exclude, tag, false) || (len(p.Include) > 0 && !anyGlob(p.Include, tag, false)) {
			continue
		}
		for _, d := range p.Destinations {
			rest, ok := strings.CutPrefix(repo, d.StripPrefix)
			if !ok || rest == "" || !ValidRepository(d.Prefix+rest) {
				return nil, errors.New("invalid mapped repository")
			}
			k := key{d.Target, d.Prefix + rest}
			if matches[k] == nil {
				matches[k] = map[string]bool{}
			}
			for _, ch := range p.Notify {
				matches[k][ch] = true
			}
		}
	}
	result := make([]Match, 0, len(matches))
	for k, chs := range matches {
		m := Match{Target: k.target, Repository: k.repo}
		for ch := range chs {
			m.Channels = append(m.Channels, ch)
		}
		slices.Sort(m.Channels)
		result = append(result, m)
	}
	sort.Slice(result, func(i, j int) bool {
		a, b := result[i], result[j]
		if a.Target != b.Target {
			return a.Target < b.Target
		}
		return a.Repository < b.Repository
	})
	return result, nil
}

func Revision(c *Config) string {
	// Registry endpoint changes invalidate prior assignments; credential values never enter this hash.
	registries := map[string]string{}
	for _, s := range c.Sources {
		registries["source/"+s.ID] = s.Host
	}
	for _, t := range c.Targets {
		registries["target/"+t.ID] = t.Host
	}
	v, _ := json.Marshal(struct {
		Version    int
		Policies   []Policy
		Registries map[string]string
	}{c.Version, c.Policies, registries})
	digest := sha256.Sum256(v)
	return hex.EncodeToString(digest[:])
}

func validateKnownMappings(c *Config) error {
	type mapping struct {
		source, repository string
		policy             Policy
	}
	seen := map[string][]mapping{}
	for i, p := range c.Policies {
		if !p.Enabled {
			continue
		}
		for _, repo := range p.Repositories {
			wildcard := strings.ContainsAny(repo, "*?")
			for j, d := range p.Destinations {
				rest, ok := strings.CutPrefix(repo, d.StripPrefix)
				if wildcard && !ok {
					continue // The concrete repository is validated when observed.
				}
				if !ok || rest == "" || (!wildcard && !ValidRepository(d.Prefix+rest)) {
					return invalid(fmt.Sprintf("POLICIES[%d].DESTINATIONS[%d]", i, j), "invalid repository mapping: check STRIP_PREFIX and PREFIX against REPOSITORIES")
				}
				key := d.Target + "/" + d.Prefix + rest
				for _, old := range seen[key] {
					if (old.source != p.Source || old.repository != repo) && tagsMayOverlap(old.policy, p) {
						return invalid(fmt.Sprintf("POLICIES[%d].DESTINATIONS[%d]", i, j), "conflicting destination mapping")
					}
				}
				seen[key] = append(seen[key], mapping{p.Source, repo, p})
			}
		}
	}
	return nil
}

func tagsMayOverlap(a, b Policy) bool {
	accept := func(p Policy, tag string) bool {
		return !anyGlob(p.Exclude, tag, false) && (len(p.Include) == 0 || anyGlob(p.Include, tag, false))
	}
	// A finite include set lets us prove disjointness, including the other policy's exclusions.
	for _, p := range []Policy{a, b} {
		finite := len(p.Include) > 0
		for _, g := range p.Include {
			if strings.ContainsAny(g, "*?") {
				finite = false
			}
		}
		if finite {
			for _, tag := range p.Include {
				if accept(a, tag) && accept(b, tag) {
					return true
				}
			}
			return false
		}
	}
	// Ambiguous wildcard ownership on a known destination requires distinct mappings.
	return true
}
