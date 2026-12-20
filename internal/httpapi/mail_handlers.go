package httpapi

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/siyamex/XCP/internal/mail"
)

func (s *Server) mailOverview(w http.ResponseWriter, r *http.Request) error {
	o, err := s.Mail.Overview(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, o)
	return nil
}

func (s *Server) createMailbox(w http.ResponseWriter, r *http.Request) error {
	var in mail.MailboxInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	m, err := s.Mail.CreateMailbox(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, m)
	return nil
}

func (s *Server) updateMailbox(w http.ResponseWriter, r *http.Request) error {
	var in mail.MailboxUpdate
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	m, err := s.Mail.UpdateMailbox(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, m)
	return nil
}

func (s *Server) setMailboxPassword(w http.ResponseWriter, r *http.Request) error {
	var in passwordInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	jobID, err := s.Mail.SetMailboxPassword(r.Context(), client(r), principal(r), r.PathValue("id"), in.Password)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) deleteMailbox(w http.ResponseWriter, r *http.Request) error {
	jobID, err := s.Mail.DeleteMailbox(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) createForwarder(w http.ResponseWriter, r *http.Request) error {
	var in mail.ForwarderInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	f, err := s.Mail.CreateForwarder(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, f)
	return nil
}

func (s *Server) deleteForwarder(w http.ResponseWriter, r *http.Request) error {
	jobID, err := s.Mail.DeleteForwarder(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) setCatchAll(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		To []string `json:"to"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	jobID, err := s.Mail.SetCatchAll(r.Context(), client(r), principal(r), r.PathValue("id"), in.To)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) mailHolds(w http.ResponseWriter, r *http.Request) error {
	items, err := s.Mail.Holds(r.Context(), principal(r))
	if err != nil {
		return err
	}
	set, err := s.Mail.HoldSettings(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "settings": set})
	return nil
}

func (s *Server) putMailHoldSettings(w http.ResponseWriter, r *http.Request) error {
	var in mail.HoldSettings
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	set, err := s.Mail.SetHoldSettings(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, set)
	return nil
}

func (s *Server) holdAccountMail(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Reason string `json:"reason"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	if err := s.Mail.SetHold(r.Context(), client(r), principal(r), r.PathValue("id"), true, in.Reason); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) releaseAccountMail(w http.ResponseWriter, r *http.Request) error {
	if err := s.Mail.SetHold(r.Context(), client(r), principal(r), r.PathValue("id"), false, ""); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) mailboxUsage(w http.ResponseWriter, r *http.Request) error {
	u, err := s.Mail.Usage(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, u)
	return nil
}

func (s *Server) mailboxCleanup(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Folder string `json:"folder"`
		Days   int    `json:"days"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	jobID, err := s.Mail.Cleanup(r.Context(), client(r), principal(r), r.PathValue("id"), in.Folder, in.Days)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) setDomainForward(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		To string `json:"to"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	jobID, err := s.Mail.SetDomainForward(r.Context(), client(r), principal(r), r.PathValue("id"), in.To)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) mailDeliverability(w http.ResponseWriter, r *http.Request) error {
	d, err := s.Mail.Deliverability(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, d)
	return nil
}

func (s *Server) repairMailDNS(w http.ResponseWriter, r *http.Request) error {
	changed, err := s.Mail.Repair(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]bool{"changed": changed})
	return nil
}

func (s *Server) mailDeliverabilityAll(w http.ResponseWriter, r *http.Request) error {
	rep, err := s.Mail.DeliverabilityAll(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, rep)
	return nil
}

func (s *Server) mailDeliveries(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	items, err := s.Mail.Deliveries(r.Context(), principal(r), r.PathValue("id"), q.Get("search"), q.Get("status"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) allMailDeliveries(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	items, err := s.Mail.AllDeliveries(r.Context(), principal(r), q.Get("search"), q.Get("status"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) repairAllMailDNS(w http.ResponseWriter, r *http.Request) error {
	res, err := s.Mail.RepairAll(r.Context(), client(r), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

func (s *Server) getMailSettings(w http.ResponseWriter, r *http.Request) error {
	set, err := s.Mail.Settings(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, set)
	return nil
}

func (s *Server) putMailSettings(w http.ResponseWriter, r *http.Request) error {
	var in mail.SettingsInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	set, jobID, err := s.Mail.SaveSettings(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"settings": set, "job_id": jobID})
	return nil
}

func (s *Server) setAutoresponder(w http.ResponseWriter, r *http.Request) error {
	var in mail.Autoresponder
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	jobID, err := s.Mail.SetAutoresponder(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) deleteAutoresponder(w http.ResponseWriter, r *http.Request) error {
	jobID, err := s.Mail.DeleteAutoresponder(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

// webmailSignon returns where the browser signs in to webmail: like
// phpMyAdmin, the host it reached the panel by, on Apache's HTTPS port.
func (s *Server) webmailSignon(w http.ResponseWriter, r *http.Request) error {
	ticket, host, err := s.Mail.Webmail(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	u := strings.Replace(phpMyAdminURL(r, ticket), "/phpmyadmin/xcp-signon.php?ticket=", "/webmail/?_xcp_ticket=", 1)
	if host != "" { // a mailbox on a node: webmail is on the node's host name (ADR-0160)
		u = "https://" + host + "/webmail/?_xcp_ticket=" + url.QueryEscape(ticket)
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": u})
	return nil
}

// mailboxProfile downloads an Apple configuration profile for a mailbox
// (USR-MAIL-12).
func (s *Server) mailboxProfile(w http.ResponseWriter, r *http.Request) error {
	name, data, err := s.Mail.MobileConfig(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/x-apple-aspen-config")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	_, _ = w.Write(data) //nolint:gosec // G705: an attachment of a non-HTML type (and nosniff)
	return nil
}

// mailAntivirus reports ClamAV (ADM-MAIL-06).
func (s *Server) mailAntivirus(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Mail.ClamAV(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) importMail(w http.ResponseWriter, r *http.Request) error {
	var in mail.ImportInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	res, err := s.Mail.ImportCSV(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store") // it can hold the passwords that were made
	writeJSON(w, http.StatusOK, res)
	return nil
}

// getMailStatistics counts the server's mail by domain, account and sender (ADM-MAIL-08).
func (s *Server) getMailStatistics(w http.ResponseWriter, r *http.Request) error {
	days := 0
	if v := r.URL.Query().Get("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			n = -1
		}
		days = n
	}
	st, err := s.Mail.Statistics(r.Context(), principal(r), days)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, st)
	return nil
}

// traceMail follows an address through the mail server's rules (ADM-MAIL-09).
func (s *Server) traceMail(w http.ResponseWriter, r *http.Request) error {
	res, err := s.Mail.Trace(r.Context(), principal(r), r.URL.Query().Get("address"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// repairMailPermissions queues a repair of the owner and modes of mail files (ADM-MAIL-10).
func (s *Server) repairMailPermissions(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		AccountID string `json:"account_id"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	id, err := s.Mail.RepairPermissions(r.Context(), client(r), principal(r), in.AccountID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": id})
	return nil
}
