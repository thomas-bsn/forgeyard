package api

import (
	"cmp"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/thomas-bsn/forgeyard/internal/compose"
	"github.com/thomas-bsn/forgeyard/internal/dns"
)

// Server messages are written in French. messagesEN gives their English, keyed by the French text, or by
// its format when it carries values (fmt verbs: %s, %d, %q…, also standing for a concatenated value).

// requestLang is the UI's language: French when it asks for it, English otherwise (also for curl).
// ?lang= is for the EventSource and WebSocket the browser opens without headers.
func requestLang(r *http.Request) string {
	l := r.URL.Query().Get("lang")
	if l == "" {
		l = r.Header.Get("Accept-Language")
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(l)), "fr") {
		return "fr"
	}
	return "en"
}

// withLang records the request's language in Content-Language, where writeError reads it back: the
// handlers then need no change to answer in the UI's language.
func withLang(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Content-Language", requestLang(r))
		}
		next.ServeHTTP(w, r)
	})
}

// langOf is the language withLang recorded for the response, for writers that have no request (writeError);
// handlers use requestLang(r).
func langOf(w http.ResponseWriter) string {
	if w.Header().Get("Content-Language") == "fr" {
		return "fr"
	}
	return "en"
}

// tr gives msg in lang. A message missing from messagesEN stays in French.
func tr(lang, msg string) string {
	if lang == "fr" || msg == "" {
		return msg
	}
	lines := strings.Split(msg, "\n") // compose.Errors lists its problems one per line
	for i, l := range lines {
		lines[i] = translate(l, 0)
	}
	return strings.Join(lines, "\n")
}

// trErrors translates the problems of a compose file.
func trErrors(lang string, errs compose.Errors) compose.Errors {
	if lang == "fr" {
		return errs
	}
	out := make(compose.Errors, len(errs))
	for i, e := range errs {
		out[i] = compose.Error{Line: e.Line, Message: tr(lang, e.Message)}
	}
	return out
}

// trKinds translates the DNS providers' help and field labels.
func trKinds(lang string, kinds []dns.Kind) []dns.Kind {
	out := slices.Clone(kinds)
	for i, k := range out {
		k.Help = tr(lang, k.Help)
		k.Fields = slices.Clone(k.Fields)
		for j, f := range k.Fields {
			k.Fields[j].Label = tr(lang, f.Label)
		}
		out[i] = k
	}
	return out
}

// trPath translates the steps and problems of a request's path (topology.go).
func trPath(lang string, steps []pathStep, diags []diagnosis) {
	for i, st := range steps {
		steps[i].Title, steps[i].Detail, steps[i].Note = tr(lang, st.Title), tr(lang, st.Detail), tr(lang, st.Note)
	}
	for i, d := range diags {
		diags[i].Message, diags[i].Help = tr(lang, d.Message), tr(lang, d.Help)
	}
}

func translate(msg string, depth int) string {
	if en, ok := messagesEN[msg]; ok {
		return en
	}
	if depth > 4 {
		return msg
	}
	for _, p := range messagePatterns() {
		m := p.re.FindStringSubmatch(msg)
		if m == nil {
			continue
		}
		args := m[1:]
		for i, verb := range p.verbs {
			if verb == 's' || verb == 'v' || verb == 'w' {
				args[i] = translate(args[i], depth+1) // a value may itself be a message
			}
		}
		return fillVerbs(p.en, args)
	}
	return msg
}

// verbPattern finds the fmt verbs of a format, with an optional argument index (%[2]s) in English.
var verbPattern = regexp.MustCompile(`%(?:\[(\d)\])?[sdqvwc]`)

type messagePattern struct {
	re    *regexp.Regexp
	verbs []byte
	en    string
	fixed int // length of the literal text: the most specific pattern wins
}

var messagePatterns = sync.OnceValue(func() []messagePattern {
	var out []messagePattern
	for fr, en := range messagesEN {
		locs := verbPattern.FindAllStringIndex(fr, -1)
		if locs == nil {
			continue
		}
		var re strings.Builder
		var verbs []byte
		re.WriteString("^")
		last := 0
		for _, l := range locs {
			re.WriteString(regexp.QuoteMeta(fr[last:l[0]]))
			verb := fr[l[1]-1]
			verbs = append(verbs, verb)
			switch verb {
			case 'd':
				re.WriteString(`(-?\d+)`)
			case 'c':
				re.WriteString(`(.)`)
			default:
				re.WriteString(`(.*?)`)
			}
			last = l[1]
		}
		re.WriteString(regexp.QuoteMeta(fr[last:]) + "$")
		out = append(out, messagePattern{regexp.MustCompile(re.String()), verbs, en, len(fr) - 2*len(locs)})
	}
	slices.SortFunc(out, func(a, b messagePattern) int {
		return cmp.Or(b.fixed-a.fixed, strings.Compare(a.en, b.en))
	})
	return out
})

// fillVerbs puts the values in an English format, in order or by their %[n] index.
func fillVerbs(format string, args []string) string {
	next := 0
	return verbPattern.ReplaceAllStringFunc(format, func(v string) string {
		i := next
		if m := verbPattern.FindStringSubmatch(v); m[1] != "" {
			i = int(m[1][0]-'0') - 1
		}
		next++
		if i < 0 || i >= len(args) {
			return v
		}
		return args[i]
	})
}
