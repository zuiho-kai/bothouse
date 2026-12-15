package core

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sync"
)

type roleQuotaResult struct {
	Quota  *RoleQuota `json:"quota"`
	Failed bool       `json:"failed,omitempty"`
}

// The team page reads one quota snapshot per refresh. The lightweight roles
// endpoint still serves callers that only need the role list.
func (m *ManagementServer) handleRoleQuotas(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*relayTimeoutBalance)
	defer cancel()
	query := r.URL.Query()

	engines := make(map[string]*Engine)
	m.mu.RLock()
	for _, name := range query["role"] {
		if engine := m.engines[name]; engine != nil {
			engines[name] = engine
		}
	}
	m.mu.RUnlock()

	results := make(map[string]roleQuotaResult, len(engines))
	var members map[string]roleQuotaResult
	var work sync.WaitGroup
	var mu sync.Mutex
	work.Go(func() { members = m.dshMemberQuotas(ctx, query["member"]) })
	for name, engine := range engines {
		work.Go(func() {
			quota := accountBalance(ctx, engine)
			mu.Lock()
			results[name] = roleQuotaResult{Quota: quota}
			mu.Unlock()
		})
	}
	work.Wait()
	mgmtJSON(w, http.StatusOK, map[string]any{"roles": results, "members": members})
}

func (m *ManagementServer) dshMemberQuotas(ctx context.Context, ids []string) map[string]roleQuotaResult {
	results := make(map[string]roleQuotaResult)
	query := make(url.Values)
	for _, id := range ids {
		if _, seen := results[id]; id != "" && !seen {
			results[id] = roleQuotaResult{}
			query.Add("member", id)
		}
	}
	if len(results) == 0 {
		return results
	}
	client, status := m.dshClient()
	var response struct {
		Quotas map[string]*RoleQuota `json:"quotas"`
	}
	failed := status.Status != "running"
	if !failed {
		err := client.get(ctx, "/collab/api/panel/member-quotas?"+query.Encode(), &response)
		var statusErr *dshHTTPError
		if errors.As(err, &statusErr) && statusErr.Code == http.StatusNotFound {
			// A running Channels plugin can predate the batch route.
			for id := range results {
				var legacy struct{ Quota *RoleQuota }
				path := "/collab/api/members/" + url.PathEscape(id) + "/quota"
				err := client.get(ctx, path, &legacy)
				results[id] = roleQuotaResult{Quota: legacy.Quota, Failed: err != nil}
			}
			return results
		}
		failed = err != nil || response.Quotas == nil
	}
	for id := range results {
		results[id] = roleQuotaResult{Quota: response.Quotas[id], Failed: failed}
	}
	return results
}
