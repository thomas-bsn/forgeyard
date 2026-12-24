package api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"

	"github.com/thomas-bsn/forgeyard/internal/compose"
	"github.com/thomas-bsn/forgeyard/internal/store/db"
)

// Every app reserves its memory limit on its node, and CPU when it asks for some, stopped or not. A node can
// be reserved up to its total minus a margin for its system, times the overcommit an admin sets. Only what
// adds a reservation (a creation, an increase, a move) is checked, in the transaction that writes it: two
// creations cannot take the same last room, and a node already over its limit keeps working.

const (
	settingOvercommitMemory = "overcommit_memory" // percent, 100 without a setting
	settingOvercommitCPU    = "overcommit_cpu"

	systemMarginPercent = 10
)

// reservation is what apps reserve on their node.
type reservation struct{ memoryMB, cpuMillis int64 }

func (r reservation) plus(o reservation) reservation {
	return reservation{r.memoryMB + o.memoryMB, r.cpuMillis + o.cpuMillis}
}

func appReservation(a db.App) reservation {
	if a.MemoryMb == 0 {
		a.MemoryMb = 512 // the agent's default, as in NodeReservations
	}
	return reservation{a.MemoryMb, a.CpuMillis}
}

func appsReservation(apps []db.App) (total reservation) {
	for _, a := range apps {
		total = total.plus(appReservation(a))
	}
	return total
}

func plannedReservation(apps []plannedApp) (total reservation) {
	for _, p := range apps {
		total = total.plus(reservation{p.MemoryMB, p.CPUMillis})
	}
	return total
}

// overcommit is how much of the nodes can be reserved, in percent of what they really have to give.
type overcommit struct {
	Memory int64 `json:"memoryPercent"`
	CPU    int64 `json:"cpuPercent"`
}

func (s *Server) loadOvercommit(ctx context.Context, q *db.Queries) (overcommit, error) {
	percent := func(key string) (int64, error) {
		v, err := s.setting(ctx, q, key)
		if err != nil || v == "" {
			return 100, err
		}
		return strconv.ParseInt(v, 10, 64)
	}
	memory, err := percent(settingOvercommitMemory)
	if err != nil {
		return overcommit{}, err
	}
	cpu, err := percent(settingOvercommitCPU)
	return overcommit{memory, cpu}, err
}

// nodeCapacity is what is reserved on a node and what can be. A total the node did not report gives an
// allocatable of 0, which is not checked.
type nodeCapacity struct {
	MemoryReserved    int64   `json:"memoryReservedBytes"` // the external containers' current use included
	MemoryAllocatable int64   `json:"memoryAllocatableBytes"`
	CPUReserved       float64 `json:"cpuReserved"` // in cores
	CPUAllocatable    float64 `json:"cpuAllocatable"`
}

func (s *Server) nodeCapacity(ctx context.Context, q *db.Queries, n db.Node) (nodeCapacity, error) {
	reserved, err := q.NodeReservations(ctx, n.ID)
	if err != nil {
		return nodeCapacity{}, err
	}
	over, err := s.loadOvercommit(ctx, q)
	if err != nil {
		return nodeCapacity{}, err
	}
	c := nodeCapacity{
		MemoryReserved:    reserved.MemoryMb << 20,
		MemoryAllocatable: n.MemoryBytes / 100 * (100 - systemMarginPercent) / 100 * over.Memory,
		CPUReserved:       float64(reserved.CpuMillis) / 1000,
		CPUAllocatable:    float64(n.Cpus*(100-systemMarginPercent)*over.CPU) / 10000,
	}
	// shortcut: unknown (0) while the node is offline or just connected, count the last known use if it matters.
	for _, x := range s.nodes.Externals()[n.ID] {
		if x.GetState() == "running" {
			c.MemoryReserved += int64(x.GetMemoryUsedBytes())
		}
	}
	return c, nil
}

// errCapacity is a refused reservation, said to the user as is.
type errCapacity struct{ error }

// checkRoom tells whether a node can take what is added to its reservations, once per resource that grows.
func (s *Server) checkRoom(ctx context.Context, q *db.Queries, n db.Node, added reservation) error {
	if added.cpuMillis > 0 {
		if live, online := s.nodes.Live(n.ID); !online || agentOutdated(live) {
			return errCapacity{fmt.Errorf("le node %s doit être en ligne avec un agent à jour pour réserver du CPU", n.Name)}
		}
	}
	c, err := s.nodeCapacity(ctx, q, n)
	if err != nil {
		return err
	}
	var memoryMB, cpuMillis int64 // missing
	if added.memoryMB > 0 && c.MemoryAllocatable > 0 {
		memoryMB = int64(math.Ceil(float64(c.MemoryReserved+added.memoryMB<<20-c.MemoryAllocatable) / (1 << 20)))
	}
	if added.cpuMillis > 0 && c.CPUAllocatable > 0 {
		cpuMillis = int64(math.Ceil(math.Round(c.CPUReserved*1000) + float64(added.cpuMillis) - math.Round(c.CPUAllocatable*1000)))
	}
	cores := strconv.FormatFloat(float64(cpuMillis)/1000, 'f', -1, 64)
	var missing string
	switch {
	case memoryMB > 0 && cpuMillis > 0:
		missing = fmt.Sprintf("%d Mo de RAM et %s CPU", memoryMB, cores)
	case memoryMB > 0:
		missing = fmt.Sprintf("%d Mo de RAM", memoryMB)
	case cpuMillis > 0:
		missing = cores + " CPU"
	default:
		return nil
	}
	return errCapacity{fmt.Errorf("le node %s n'a pas assez de place : il manque %s. Un admin peut augmenter le sur-engagement dans Réglages › Capacité", n.Name, missing)}
}

// placeOn gives the first of the nodes that can take a new reservation.
func (s *Server) placeOn(ctx context.Context, q *db.Queries, nodes []db.Node, added reservation) (db.Node, error) {
	var first error
	for _, n := range nodes {
		err := s.checkRoom(ctx, q, n, added)
		if err == nil {
			return n, nil
		}
		if !errors.As(err, new(errCapacity)) {
			return db.Node{}, err
		}
		if first == nil {
			first = err
		}
	}
	if len(nodes) > 1 {
		first = errCapacity{fmt.Errorf("aucun node en ligne n'a assez de place : %w", first)}
	}
	return db.Node{}, first
}

// checkGrowth checks what an edit adds to the reservations of an app or a project, on its node and on the
// one it is leaving, if any.
func (s *Server) checkGrowth(ctx context.Context, q *db.Queries, before, after reservation, nodeIDs ...int64) error {
	for _, id := range nodeIDs {
		if id == 0 {
			continue
		}
		n, err := q.GetNode(ctx, id)
		if err != nil {
			return err
		}
		if err := s.checkRoom(ctx, q, n, reservation{after.memoryMB - before.memoryMB, after.cpuMillis - before.cpuMillis}); err != nil {
			return err
		}
	}
	return nil
}

// writeCapacityError answers a refused reservation; it reports whether err was one.
func writeCapacityError(w http.ResponseWriter, err error) bool {
	var ce errCapacity
	if !errors.As(err, &ce) {
		return false
	}
	writeError(w, http.StatusConflict, ce.Error())
	return true
}

// cpuMillis reads the CPU reservation of a form, in cores: 0 for none.
func cpuMillis(cores float64) (int64, bool) {
	if cores == 0 {
		return 0, true
	}
	millis, ok := compose.CPUMillis(cores)
	return int64(millis), ok
}

func (s *Server) handleGetCapacitySettings(w http.ResponseWriter, r *http.Request) {
	over, err := s.loadOvercommit(r.Context(), s.store.Queries)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, over)
}

func (s *Server) handlePutCapacitySettings(w http.ResponseWriter, r *http.Request) {
	var body overcommit
	if !decodeJSON(w, r, &body) {
		return
	}
	if min(body.Memory, body.CPU) < 100 || max(body.Memory, body.CPU) > 1000 {
		writeError(w, http.StatusBadRequest, "sur-engagement : entre 100 et 1000 %")
		return
	}
	ctx := r.Context()
	if err := s.store.InTx(ctx, func(q *db.Queries) error {
		return storeSettings(ctx, q, map[string]string{
			settingOvercommitMemory: strconv.FormatInt(body.Memory, 10), settingOvercommitCPU: strconv.FormatInt(body.CPU, 10)})
	}); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.logger.Info("overcommit changed", "memory", body.Memory, "cpu", body.CPU, "by", currentUser(r).DisplayName)
	s.handleGetCapacitySettings(w, r)
}
