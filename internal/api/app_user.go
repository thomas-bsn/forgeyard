package api

import (
	"strconv"
	"strings"

	"github.com/thomas-bsn/forgeyard/internal/agentpb"
)

const errAgentUser = "l'agent de ce node doit être mis à jour pour lancer une app avec un utilisateur choisi"

// validAppUser accepts nothing, a uid or uid:gid: a name would be looked up in the image, and mean another
// user in another one.
func validAppUser(user string) bool {
	if user == "" {
		return true
	}
	uid, gid, both := strings.Cut(user, ":")
	return validUserID(uid) && (!both || validUserID(gid))
}

func validUserID(id string) bool {
	n, err := strconv.ParseInt(id, 10, 32) // Docker's own limit
	return err == nil && n >= 0 && strconv.FormatInt(n, 10) == id
}

// agentIgnoresUser tells whether a connected node's agent is too old to apply an app's user.
func (s *Server) agentIgnoresUser(nodeID int64, user string) bool {
	live, online := s.nodes.Live(nodeID)
	return user != "" && online && !live.AppUser
}

// bindRight is what the app's main process can do in a bind mount: ok, denied or unknown; no write for a
// read-only one.
type bindRight struct {
	Target string `json:"target"`
	Read   string `json:"read"`
	Write  string `json:"write,omitempty"`
}

func bindAccessAPI(list []*agentpb.BindAccess) []bindRight {
	var out []bindRight
	for _, a := range list {
		out = append(out, bindRight{Target: a.GetTarget(), Read: a.GetRead(), Write: a.GetWrite()})
	}
	return out
}
