package httpapi

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/siyamex/XCP/internal/billing"

	"github.com/siyamex/XCP/internal/tickets"
)

// Tickets between customers, resellers and the admin (ADR-0106).

func (s *Server) listTickets(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	l, err := s.Tickets.List(r.Context(), principal(r), tickets.ListFilter{
		Status: q.Get("status"), All: q.Get("scope") == "all", DepartmentID: q.Get("department"), Priority: q.Get("priority"), AssigneeID: q.Get("assignee"), Query: q.Get("q"),
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, l)
	return nil
}

func (s *Server) createTicket(w http.ResponseWriter, r *http.Request) error {
	var in tickets.CreateInput
	if err := decodeJSONLimit(w, r, &in, maxTicketBody); err != nil {
		return err
	}
	t, err := s.Tickets.Create(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, t)
	return nil
}

func (s *Server) getTicket(w http.ResponseWriter, r *http.Request) error {
	t, err := s.Tickets.Get(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, t)
	return nil
}

func (s *Server) replyTicket(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Body  string         `json:"body"`
		Note  bool           `json:"note"`
		Files []tickets.File `json:"files,omitempty"`
	}
	if err := decodeJSONLimit(w, r, &in, maxTicketBody); err != nil {
		return err
	}
	t, err := s.Tickets.Reply(r.Context(), client(r), principal(r), r.PathValue("id"), in.Body, in.Note, in.Files)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, t)
	return nil
}

func (s *Server) closeTicket(w http.ResponseWriter, r *http.Request) error {
	t, err := s.Tickets.Close(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, t)
	return nil
}

func (s *Server) escalateTicket(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Why string `json:"why"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	t, err := s.Tickets.Escalate(r.Context(), client(r), principal(r), r.PathValue("id"), in.Why)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, t)
	return nil
}

func (s *Server) mergeTicket(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Into string `json:"into"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	t, err := s.Tickets.Merge(r.Context(), client(r), principal(r), r.PathValue("id"), in.Into)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, t)
	return nil
}

func (s *Server) rateTicket(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Rating int    `json:"rating"`
		Note   string `json:"note"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	t, err := s.Tickets.Rate(r.Context(), client(r), principal(r), r.PathValue("id"), in.Rating, in.Note)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, t)
	return nil
}

// maxTicketBody fits three files of 2 MiB in base64 (ADR-0213).
const maxTicketBody = 9 << 20

func (s *Server) updateTicket(w http.ResponseWriter, r *http.Request) error {
	var in tickets.UpdateInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	t, err := s.Tickets.Update(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, t)
	return nil
}

func (s *Server) ticketOptions(w http.ResponseWriter, r *http.Request) error {
	o, err := s.Tickets.Options(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, o)
	return nil
}

func (s *Server) putTicketDesk(w http.ResponseWriter, r *http.Request) error {
	var in tickets.DeskInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	o, err := s.Tickets.SetDesk(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, o)
	return nil
}

func (s *Server) ticketReport(w http.ResponseWriter, r *http.Request) error {
	rep, err := s.Tickets.Report(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, rep)
	return nil
}

// ticketFile sends a file of a ticket as a download, never to be shown in the page.
func (s *Server) ticketFile(w http.ResponseWriter, r *http.Request) error {
	name, data, err := s.Tickets.Attachment(r.Context(), principal(r), r.PathValue("id"), r.PathValue("file"))
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, err = w.Write(data) //nolint:gosec // G705: an octet-stream download with nosniff, never rendered
	return err
}

func (s *Server) newTicketInboundSecret(w http.ResponseWriter, r *http.Request) error {
	secret, err := s.Tickets.NewInboundSecret(r.Context(), client(r), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]string{"secret": secret})
	return nil
}

// ticketInbound takes a mail for the support desk from the mail system or a provider's inbound hook, signed like the bridges
// (X-XCP-Signature, ADR-0210) with the secret the admin made.
func (s *Server) ticketInbound(w http.ResponseWriter, r *http.Request) error {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		return err
	}
	secret := s.Tickets.InboundSecret(r.Context())
	if err := billing.VerifySignature(secret, body, r.Header.Get("X-XCP-Signature"), time.Now()); err != nil {
		return newAPIError(http.StatusUnauthorized, "bad_signature", "the mail is not signed with the support desk's secret")
	}
	var in tickets.InboundMail
	if err := json.Unmarshal(body, &in); err != nil {
		return newAPIError(http.StatusBadRequest, "bad_json", "invalid JSON body: "+err.Error())
	}
	th, err := s.Tickets.Inbound(r.Context(), client(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]string{"ticket": th.Ticket.ID})
	return nil
}

// ---- the knowledgebase (ADR-0226) ----

func (s *Server) listArticles(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Tickets.Articles(r.Context(), principal(r), r.URL.Query().Get("q"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": v})
	return nil
}

func (s *Server) getArticle(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Tickets.Article(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) saveArticle(w http.ResponseWriter, r *http.Request, id string, status int) error {
	var in tickets.ArticleInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Tickets.SaveArticle(r.Context(), client(r), principal(r), id, in)
	if err != nil {
		return err
	}
	writeJSON(w, status, v)
	return nil
}

func (s *Server) createArticle(w http.ResponseWriter, r *http.Request) error {
	return s.saveArticle(w, r, "", http.StatusCreated)
}

func (s *Server) updateArticle(w http.ResponseWriter, r *http.Request) error {
	return s.saveArticle(w, r, r.PathValue("id"), http.StatusOK)
}

func (s *Server) deleteArticle(w http.ResponseWriter, r *http.Request) error {
	if err := s.Tickets.DeleteArticle(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) publicArticles(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Tickets.PublicArticles(r.Context(), r.URL.Query().Get("q"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": v})
	return nil
}

func (s *Server) publicArticle(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Tickets.PublicArticle(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}
