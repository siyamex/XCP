package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/siyamex/XCP/internal/accounts"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

func (s *Server) listAccounts(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	items, err := s.Accounts.List(r.Context(), principal(r), q.Get("search"), q.Get("status"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": accounts.WithTag(items, q.Get("tag"))})
	return nil
}

func (s *Server) getAccount(w http.ResponseWriter, r *http.Request) error {
	a, err := s.Accounts.Get(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, a)
	return nil
}

func (s *Server) getAccountNote(w http.ResponseWriter, r *http.Request) error {
	n, err := s.Accounts.Note(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, n)
	return nil
}

func (s *Server) putAccountNote(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Note string   `json:"note"`
		Tags []string `json:"tags"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	n, err := s.Accounts.SetNote(r.Context(), client(r), principal(r), r.PathValue("id"), in.Note, in.Tags)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, n)
	return nil
}

func (s *Server) createAccount(w http.ResponseWriter, r *http.Request) error {
	var in accounts.CreateInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	a, err := s.Accounts.Create(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, a) // the Linux side is set up by the job in a.job_id
	return nil
}

func (s *Server) updateAccount(w http.ResponseWriter, r *http.Request) error {
	var in accounts.UpdateInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	a, err := s.Accounts.Update(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, a)
	return nil
}

func (s *Server) suspendAccount(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Reason string `json:"reason"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	a, err := s.Accounts.Suspend(r.Context(), client(r), principal(r), r.PathValue("id"), in.Reason)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, a)
	return nil
}

func (s *Server) unsuspendAccount(w http.ResponseWriter, r *http.Request) error {
	a, err := s.Accounts.Unsuspend(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, a)
	return nil
}

func (s *Server) setAccountPassword(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Password   string `json:"password"`
		MustChange bool   `json:"must_change"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	if err := s.Accounts.SetPassword(r.Context(), client(r), principal(r), r.PathValue("id"), in.Password, in.MustChange); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// moveAccounts gives accounts to another owner (ADM-ACC-08).
func (s *Server) moveAccounts(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		AccountIDs []string `json:"account_ids"`
		OwnerID    string   `json:"owner_id"`
		PackageID  string   `json:"package_id"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	items, err := s.Accounts.Move(r.Context(), client(r), principal(r), in.AccountIDs, in.OwnerID, in.PackageID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

// accountUsage lists the caller's accounts by disk and traffic (RSL-ACC-08).
func (s *Server) accountUsage(w http.ResponseWriter, r *http.Request) error {
	minPct, _ := strconv.ParseInt(r.URL.Query().Get("min"), 10, 64)
	items, err := s.Accounts.Usage(r.Context(), principal(r), minPct)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) accountSignIn(w http.ResponseWriter, r *http.Request) error {
	out, err := s.Accounts.SignInState(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) requireAccountPasswordChange(w http.ResponseWriter, r *http.Request) error {
	if err := s.Accounts.RequirePasswordChange(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) resetAccountMFA(w http.ResponseWriter, r *http.Request) error {
	if err := s.Accounts.ResetMFA(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) impersonateAccount(w http.ResponseWriter, r *http.Request) error {
	token, err := s.Accounts.Impersonate(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	// The browser now has the customer's session; the person's own ends with it.
	_ = s.Auth.Logout(r.Context(), client(r), sessionToken(r))
	s.setSessionCookie(w, token)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"csrf_token": auth.CSRFToken(token)})
	return nil
}

func (s *Server) terminateAccount(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Confirm string `json:"confirm"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	a, err := s.Accounts.Terminate(r.Context(), client(r), principal(r), r.PathValue("id"), in.Confirm)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, a)
	return nil
}

func (s *Server) listPHPVersions(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Accounts.PHPVersions(r.Context(), principal(r))
	if err != nil {
		return err
	}
	def, _ := s.Settings.PHPDefaults(r.Context())
	if def == "" && len(v) > 0 {
		def = v[len(v)-1]
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": v, "default": def})
	return nil
}

type jobJSON struct {
	ID         string          `json:"id"`
	Kind       string          `json:"kind"`
	Status     string          `json:"status"`
	Progress   int             `json:"progress"`
	Attempts   int             `json:"attempts"`
	Error      string          `json:"error,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
	AccountID  string          `json:"account_id,omitempty"`
	CreatedAt  time.Time       `json:"created_at"`
	FinishedAt *time.Time      `json:"finished_at,omitempty"`
}

func (s *Server) getJob(w http.ResponseWriter, r *http.Request) error {
	p := principal(r)
	if p.Login.Role != store.RoleAdmin && p.Login.Role != store.RoleUser && p.Login.Role != store.RoleReseller {
		return apperr.ErrForbidden
	}
	j, err := s.Jobs.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if p.Login.Role == store.RoleReseller && j.CreatedBy != p.Login.ID {
		// A reseller sees the jobs it started and those of the accounts it may see.
		if j.AccountID == "" {
			return store.ErrNotFound
		}
		if _, err := s.Accounts.Get(r.Context(), p, j.AccountID); err != nil {
			return store.ErrNotFound
		}
	}
	if p.Login.Role == store.RoleUser && (j.AccountID == "" || j.AccountID != p.Login.AccountID) {
		return store.ErrNotFound // users see only their own account's jobs
	}
	if (p.Login.IsSubUser() || p.Login.IsStaff()) && j.CreatedBy != p.Login.ID {
		return store.ErrNotFound // a sub-user or a staff login sees only the jobs it started
	}
	writeJSON(w, http.StatusOK, jobJSON{
		ID: j.ID, Kind: j.Kind, Status: string(j.Status), Progress: j.Progress, Attempts: j.Attempts,
		Error: j.Error, Result: j.Result, AccountID: j.AccountID, CreatedAt: j.CreatedAt, FinishedAt: j.FinishedAt,
	})
	return nil
}

// convertDomain makes an account of its own of an addon domain (ADM-ACC-17, ADR-0096).
func (s *Server) convertDomain(w http.ResponseWriter, r *http.Request) error {
	var in accounts.ConvertInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	a, err := s.Accounts.ConvertDomain(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, a)
	return nil
}

// renameAccount renames an account's username (ADM-ACC-07, ADR-0099).
func (s *Server) renameAccount(w http.ResponseWriter, r *http.Request) error {
	var in accounts.RenameInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	a, err := s.Accounts.RenameAccount(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, a)
	return nil
}

// setAccountDemo turns demo mode on or off (ADM-ACC-13, ADR-0102).
func (s *Server) setAccountDemo(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Demo bool `json:"demo"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	a, err := s.Accounts.SetDemo(r.Context(), client(r), principal(r), r.PathValue("id"), in.Demo)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, a)
	return nil
}

// moveAccountToNode queues the move of an account to another node, or back to this server (ADR-0120).
func (s *Server) moveAccountToNode(w http.ResponseWriter, r *http.Request) error {
	var in accounts.MoveInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	a, err := s.Accounts.MoveAccount(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, a)
	return nil
}

// moveAccountDatabases queues the move of an account's MariaDB databases to another database server (ADR-0124).
func (s *Server) moveAccountDatabases(w http.ResponseWriter, r *http.Request) error {
	var in accounts.DBMoveInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	a, err := s.Accounts.MoveDatabases(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, a)
	return nil
}
