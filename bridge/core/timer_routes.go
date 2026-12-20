package core

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// An explicit empty model matches callers using their project's default.
// A missing model must never silently select that group.
type timerRoute struct {
	Project       string  `json:"project"`
	SessionKey    string  `json:"session_key"`
	Model         *string `json:"model"`
	TargetProject string  `json:"target_project"`
	TargetModel   string  `json:"target_model"`
}

type timerRouteList struct {
	Routes []timerRoute `json:"routes"`
}

func (ts *TimerScheduler) routesPath() string {
	return filepath.Join(filepath.Dir(ts.store.path), "routes.json")
}

// Read the atomic snapshot at admission. Existing jobs and restart recovery
// always keep the project and model saved in jobs.json.
func (ts *TimerScheduler) readRoutes() (timerRouteList, error) {
	f, err := os.Open(ts.routesPath())
	if os.IsNotExist(err) {
		return timerRouteList{Routes: []timerRoute{}}, nil
	}
	if err != nil {
		return timerRouteList{}, fmt.Errorf("open timer routes: %w", err)
	}
	defer f.Close()
	list, err := decodeTimerRoutes(f)
	if err != nil {
		return timerRouteList{}, fmt.Errorf("read stored timer routes: %w", err)
	}
	return list, nil
}

func decodeTimerRoutes(r io.Reader) (timerRouteList, error) {
	var list timerRouteList
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&list); err != nil {
		return list, fmt.Errorf("decode timer routes: %w", err)
	}
	if list.Routes == nil {
		return list, fmt.Errorf("expected a routes array")
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		if err != nil {
			return list, fmt.Errorf("decode trailing timer route data: %w", err)
		}
		return list, fmt.Errorf("expected a single timer routes object")
	}
	seen := map[[3]string]bool{}
	for _, route := range list.Routes {
		if route.Model == nil || strings.TrimSpace(*route.Model) != *route.Model {
			return list, fmt.Errorf("explicit model required (empty string for project default)")
		}
		for _, field := range []string{route.Project, route.SessionKey, route.TargetProject, route.TargetModel} {
			if field == "" || strings.TrimSpace(field) != field {
				return list, fmt.Errorf("project, session_key, target_project and target_model required")
			}
		}
		key := [3]string{route.Project, route.SessionKey, *route.Model}
		if seen[key] {
			return list, fmt.Errorf("duplicate timer route")
		}
		seen[key] = true
	}
	return list, nil
}

func (ts *TimerScheduler) checkRoute(route timerRoute) error {
	ts.mu.RLock()
	from, to := ts.engines[route.Project], ts.engines[route.TargetProject]
	ts.mu.RUnlock()
	for _, e := range []*Engine{from, to} {
		if e == nil {
			return fmt.Errorf("unknown timer route project")
		}
		if e.isChatDenied(route.SessionKey, nil) {
			return fmt.Errorf("timer route denied for project %q", e.name)
		}
		if err := validateCronTarget(e, &CronJob{SessionKey: route.SessionKey}); err != nil {
			return fmt.Errorf("validate timer route for project %q: %w", e.name, err)
		}
	}
	if ok, why := to.reviewModelSupport(route.TargetModel); !ok {
		return fmt.Errorf("unsupported target model %q: %s", route.TargetModel, why)
	}
	return nil
}

// Only independent model turns may change owners. Never move a workspace
// delivery, an existing conversation, or a request carrying a permission override.
func (ts *TimerScheduler) routePrompt(job *TimerJob) error {
	if !job.wakesModel() || !ts.UsesNewSession(job) || job.TaskHandoff != "" ||
		job.ReplyBoard != 0 || job.InjectIfBusy || job.Mode != "" || job.WorkDir != "" {
		return nil
	}
	list, err := ts.readRoutes()
	if err != nil {
		return fmt.Errorf("route timer for project %q: %w", job.Project, err)
	}
	for _, route := range list.Routes {
		if route.Project != job.Project || route.SessionKey != job.SessionKey || *route.Model != job.Model {
			continue
		}
		if err := ts.checkRoute(route); err != nil {
			return fmt.Errorf("route timer from %q to %q: %w", job.Project, route.TargetProject, err)
		}
		job.Project, job.Model, job.OwnerOnly = route.TargetProject, route.TargetModel, true
		// Keep this turn independent if the instance default changes before it fires.
		job.SessionMode = "new_per_run"
		break
	}
	return nil
}

func (m *ManagementServer) handleTimerRoutes(w http.ResponseWriter, r *http.Request) {
	ts := m.timerScheduler
	if ts == nil {
		mgmtError(w, http.StatusServiceUnavailable, "timer scheduler not available")
		return
	}
	switch r.Method {
	case http.MethodGet:
		list, err := ts.readRoutes()
		if err != nil {
			mgmtError(w, http.StatusInternalServerError, err.Error())
			return
		}
		mgmtJSON(w, http.StatusOK, list)
	case http.MethodPut:
		// The legacy management wrapper accepts unauthenticated requests
		// when no token is configured. It cannot authorize an owner change.
		if strings.TrimSpace(m.token) == "" {
			mgmtError(w, http.StatusForbidden, "timer route changes require management authentication")
			return
		}
		list, err := decodeTimerRoutes(r.Body)
		if err != nil {
			mgmtError(w, http.StatusBadRequest, err.Error())
			return
		}
		for _, route := range list.Routes {
			if err := ts.checkRoute(route); err != nil {
				mgmtError(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		data, err := json.Marshal(list)
		if err == nil {
			err = AtomicWriteFile(ts.routesPath(), data, 0600)
		}
		if err != nil {
			mgmtError(w, http.StatusInternalServerError, err.Error())
			return
		}
		mgmtJSON(w, http.StatusOK, list)
	default:
		mgmtError(w, http.StatusMethodNotAllowed, "GET or PUT only")
	}
}
