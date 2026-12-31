package httpapi

import (
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/siyamex/XCP/internal/config"
	"github.com/siyamex/XCP/internal/databases"
	"github.com/siyamex/XCP/internal/store"
)

type nameInput struct {
	Name string `json:"name"`
}

type passwordInput struct {
	Password string `json:"password"`
}

func (s *Server) databasesOverview(w http.ResponseWriter, r *http.Request) error {
	o, err := s.Databases.Overview(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, o)
	return nil
}

func (s *Server) createDatabase(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Engine string `json:"engine"`
		Name   string `json:"name"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	d, err := s.Databases.CreateDatabase(r.Context(), client(r), principal(r), r.PathValue("id"), in.Engine, in.Name)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, d) // created by the job in d.job_id
	return nil
}

func (s *Server) databaseWizard(w http.ResponseWriter, r *http.Request) error {
	var in databases.WizardInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	res, err := s.Databases.Wizard(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, res)
	return nil
}

func (s *Server) renameDatabase(w http.ResponseWriter, r *http.Request) error {
	var in nameInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	d, err := s.Databases.RenameDatabase(r.Context(), client(r), principal(r), r.PathValue("id"), in.Name)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, d)
	return nil
}

func (s *Server) deleteDatabase(w http.ResponseWriter, r *http.Request) error {
	jobID, err := s.Databases.DeleteDatabase(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) maintainDatabase(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Action string `json:"action"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	jobID, err := s.Databases.Maintain(r.Context(), client(r), principal(r), r.PathValue("id"), in.Action)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) exportDatabase(w http.ResponseWriter, r *http.Request) error {
	jobID, err := s.Databases.Export(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) importDatabase(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	jobID, err := s.Databases.Import(r.Context(), client(r), principal(r), r.PathValue("id"), in.Path)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) getDBRemote(w http.ResponseWriter, r *http.Request) error {
	rm, err := s.Databases.Remote(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, rm)
	return nil
}

func (s *Server) putDBRemote(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Hosts []string `json:"hosts"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	rm, jobID, err := s.Databases.SetRemote(r.Context(), client(r), principal(r), r.PathValue("id"), in.Hosts)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"hosts": rm.Hosts, "enabled": rm.Enabled, "job_id": jobID})
	return nil
}

func (s *Server) setMySQLRemote(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	if err := s.Databases.SetRemoteEnabled(r.Context(), client(r), principal(r), in.Enabled); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) databaseMap(w http.ResponseWriter, r *http.Request) error {
	m, err := s.Databases.Map(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, m)
	return nil
}

func (s *Server) dropOrphanDatabase(w http.ResponseWriter, r *http.Request) error {
	if err := s.Databases.DropOrphan(r.Context(), client(r), principal(r), r.PathValue("kind"), r.PathValue("name")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) repairMissingDatabases(w http.ResponseWriter, r *http.Request) error {
	n, err := s.Databases.RepairMissing(r.Context(), client(r), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]int{"accounts": n})
	return nil
}

func (s *Server) createDBUser(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Engine   string `json:"engine"`
		Name     string `json:"name"`
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	u, err := s.Databases.CreateUser(r.Context(), client(r), principal(r), r.PathValue("id"), in.Engine, in.Name, in.Password)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, u)
	return nil
}

func (s *Server) setDBUserPassword(w http.ResponseWriter, r *http.Request) error {
	var in passwordInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	jobID, err := s.Databases.SetPassword(r.Context(), client(r), principal(r), r.PathValue("id"), in.Password)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) deleteDBUser(w http.ResponseWriter, r *http.Request) error {
	jobID, err := s.Databases.DeleteUser(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) setDBGrant(w http.ResponseWriter, r *http.Request) error {
	var in databases.GrantInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	jobID, err := s.Databases.SetGrant(r.Context(), client(r), principal(r), r.PathValue("id"), r.PathValue("database_id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) revokeDBGrant(w http.ResponseWriter, r *http.Request) error {
	jobID, err := s.Databases.RevokeGrant(r.Context(), client(r), principal(r), r.PathValue("id"), r.PathValue("database_id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func toolsURL(host string) string { return "https://" + host + ":" + strconv.Itoa(config.ToolsPort) }

// phpMyAdminURL is where the browser signs in to phpMyAdmin: the host it
// reached the panel by, on the port those tools have (ADR-0006, ADR-0260).
func phpMyAdminURL(r *http.Request, ticket string) string {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return toolsURL(host) + "/phpmyadmin/xcp-signon.php?ticket=" + url.QueryEscape(ticket)
}

func (s *Server) phpMyAdminSignon(w http.ResponseWriter, r *http.Request) error {
	ticket, host, err := s.Databases.Signon(r.Context(), client(r), principal(r), r.PathValue("id"), store.EngineMySQL)
	if err != nil {
		return err
	}
	u := phpMyAdminURL(r, ticket)
	if host != "" { // an account on a node: its phpMyAdmin is on the node's host name (ADR-0159)
		u = toolsURL(host) + "/phpmyadmin/xcp-signon.php?ticket=" + url.QueryEscape(ticket)
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": u})
	return nil
}

// adminerSignon opens Adminer for an account's PostgreSQL databases (ADR-0257).
func (s *Server) adminerSignon(w http.ResponseWriter, r *http.Request) error {
	ticket, host, err := s.Databases.Signon(r.Context(), client(r), principal(r), r.PathValue("id"), store.EnginePG)
	if err != nil {
		return err
	}
	u := strings.Replace(phpMyAdminURL(r, ticket), "/phpmyadmin/xcp-signon.php?", "/adminer/?", 1)
	if host != "" {
		u = toolsURL(host) + "/adminer/?ticket=" + url.QueryEscape(ticket)
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": u})
	return nil
}

func (s *Server) mysqlStatus(w http.ResponseWriter, r *http.Request) error {
	st, err := s.Databases.Status(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, st)
	return nil
}

func (s *Server) setMySQLRootPassword(w http.ResponseWriter, r *http.Request) error {
	var in passwordInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	if err := s.Databases.SetRootPassword(r.Context(), client(r), principal(r), in.Password); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
