package main

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/siyamex/XCP/internal/messages"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/tickets"
)

// ticketNotifier tells the other side of a ticket by email, off the request: the customer through the
// notice "ticket_reply" (so the admin's and the reseller's texts and the master switch apply), the
// reseller and the admin with a plain message to their own address.
func ticketNotifier(db *store.DB, msgs *messages.Service, from, panelURL func(context.Context) string, log *slog.Logger) func(context.Context, tickets.Event) {
	roleName := map[string]string{store.RoleUser: "The customer", store.RoleReseller: "The reseller", store.RoleAdmin: "Support"}
	snippet := func(s string) string {
		if utf8.RuneCountInString(s) > 1500 {
			r := []rune(s)
			return string(r[:1500]) + "…"
		}
		return s
	}
	return func(reqCtx context.Context, e tickets.Event) {
		go func() {
			// Off the request: it may end before the mail is out, but its values (the request id) stay.
			ctx, cancel := context.WithTimeout(context.WithoutCancel(reqCtx), 30*time.Second)
			defer cancel()
			t, m := e.Ticket, e.Message
			if !e.ToHandle {
				if t.AccountID != "" {
					if a, err := db.AccountByID(ctx, t.AccountID); err == nil {
						msgs.Notify(ctx, a, messages.NoticeTicketReply, map[string]string{"subject": t.Subject, "from": roleName[m.AuthorRole], "message": snippet(m.Body)})
					}
					return
				}
				if l, err := db.LoginByID(ctx, t.OpenerID); err == nil && l.Email != "" {
					send(ctx, log, from, l.Email, "Reply to your ticket: "+t.Subject, fmt.Sprintf("%s answered your ticket %q:\n\n%s\n\nAnswer in the panel: %s/tickets\n", roleName[m.AuthorRole], t.Subject, snippet(m.Body), panelURL(ctx)))
				}
				return
			}
			to := ""
			if t.HandlerID == "" {
				_ = db.GetSetting(ctx, "server.admin_email", &to)
			} else if l, err := db.LoginByID(ctx, t.HandlerID); err == nil {
				to = l.Email
			}
			if to == "" {
				return
			}
			what := "wrote"
			if m.ID == "" {
				what = "handed this ticket to you"
			}
			body := snippet(m.Body)
			if body == "" {
				body = "(no note)"
			}
			send(ctx, log, from, to, "Ticket: "+t.Subject, fmt.Sprintf("%s %s %s:\n\n%s\n\nOpen it in the panel: %s/tickets\n", roleName[m.AuthorRole], strings.TrimSpace(m.AuthorName), what, body, panelURL(ctx)))
		}()
	}
}

func send(ctx context.Context, log *slog.Logger, from func(context.Context) string, to, subject, body string) {
	if err := (messages.SMTP{}).Send(ctx, from(ctx), to, subject, body); err != nil {
		log.Warn("ticket mail", "err", err)
	}
}
