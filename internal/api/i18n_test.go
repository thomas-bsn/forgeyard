package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/thomas-bsn/forgeyard/internal/agentpb"
)

func TestTranslateMessages(t *testing.T) {
	cases := []struct{ lang, fr, want string }{
		{"fr", "non connecté", "non connecté"},
		{"en", "non connecté", "not signed in"},
		{"en", "un message que personne n'a traduit", "un message que personne n'a traduit"},
		// A format with a value, then a prefix whose end is itself a known message.
		{"en", "ce node héberge encore 3 app(s) : supprimez-les d'abord", "this node still hosts 3 app(s): delete them first"},
		{"en", "Discord ne répond pas : non connecté", "Discord is not responding: not signed in"},
		{"en", "service web : image est obligatoire (une image publiée, build n'est pas pris en charge)",
			"service web: image is required (a published image; build is not supported)"},
		// Compose problems, one per line, each with its own parts.
		{"en", "Compose invalide : ligne 3 : web : un objet est attendu\nligne 4 : variable FOO : obligatoire",
			"invalid Compose: line 3: web: an object is expected\nline 4: variable FOO: required"},
		{"en", "web.mem_limit : entre 64m et 16g", "web.mem_limit: between 64m and 16g"},
	}
	for _, c := range cases {
		if got := tr(c.lang, c.fr); got != c.want {
			t.Errorf("tr(%s, %q) = %q, want %q", c.lang, c.fr, got, c.want)
		}
	}
}

func TestErrorsFollowAcceptLanguage(t *testing.T) {
	ts, _ := newTestServer(t)
	for _, c := range []struct{ header, query, want string }{
		{"", "", "not signed in"},
		{"en-US,en;q=0.9", "", "not signed in"},
		{"fr-FR,fr;q=0.9", "", "non connecté"},
		{"fr", "?lang=en", "not signed in"},
	} {
		req, _ := http.NewRequest("GET", ts.URL+"/api/auth/me"+c.query, nil)
		if c.header != "" {
			req.Header.Set("Accept-Language", c.header)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var e errorResponse
		json.NewDecoder(resp.Body).Decode(&e)
		resp.Body.Close()
		if e.Error != c.want {
			t.Errorf("Accept-Language %q%s: %q, want %q", c.header, c.query, e.Error, c.want)
		}
	}
}

// The setup wizard sends an error back to the domain step when it names one of these (Setup.tsx).
var domainWords = regexp.MustCompile(`(?i)domain|IP|port|fournisseur|provider|zone|token|Cloudflare|OVH|Gandi|Porkbun`)

func TestDomainStepWordsSurviveTranslation(t *testing.T) {
	for fr, en := range messagesEN {
		// "porte" (has a name) only matches by accident.
		if domainWords.MatchString(strings.ReplaceAll(fr, "porte", "")) && !domainWords.MatchString(en) {
			t.Errorf("%q → %q loses the word that sends the wizard back to the domain step", fr, en)
		}
	}
}

// The browser's EventSource sends no header: the end of a log stream follows ?lang=.
func TestLogStreamEndFollowsLang(t *testing.T) {
	for lang, want := range map[string]string{
		"en": "No container for this app: it has not started yet.",
		"fr": "Aucun conteneur pour cette app : elle n'a pas encore démarré.",
	} {
		lines := make(chan *agentpb.LogLine, 2)
		lines <- &agentpb.LogLine{Text: "Aucun conteneur pour cette app : elle n'a pas encore démarré.", Stderr: true, End: true}
		close(lines)
		w := httptest.NewRecorder()
		(&Server{}).streamLogs(w, httptest.NewRequest("GET", "/api/apps/1/logs?tail=300&lang="+lang, nil), lines, nil)
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("lang=%s: %s, want %q", lang, w.Body.String(), want)
		}
	}
}
