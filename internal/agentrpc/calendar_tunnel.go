package agentrpc

import (
	"context"
	"encoding/base64"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/validate"
)

// Calendars of mailboxes on a node (ADR-0163). The panel signs the mailbox in (its password, as for a mailbox here) and sends the CalDAV or CardDAV
// request through the tunnel with the target "calendar"; the agent passes it to this machine's Radicale as that mailbox, with the secret only it and
// Radicale know, so no secret leaves the node. A request may only reach the mailbox's own collections.

// TunnelCalendar is the tunnel target of a node's Radicale.
const TunnelCalendar = "calendar"

const tunnelCalendar = TunnelCalendar

const (
	// DefaultCalendarUpstream is the node's Radicale, set up with its mail server by xcp-install.
	DefaultCalendarUpstream = "127.0.0.1:5232"
	// DefaultCalendarSecret is the secret Radicale's sign-in module accepts.
	DefaultCalendarSecret = "/etc/radicale/xcp-secret" //nolint:gosec // G101: a file path, not a credential
)

// calendarMethods are the methods of CalDAV and CardDAV that Radicale serves (as calendar.allMethods).
var calendarMethods = []string{"OPTIONS", "GET", "HEAD", "PROPFIND", "REPORT", "PROPPATCH", "MKCOL", "MKCALENDAR", "PUT", "DELETE", "MOVE"}

// calendarRequestHeaders are the request headers of a DAV client worth carrying; Authorization is never one of them.
var calendarRequestHeaders = []string{"Content-Type", "Depth", "If-Match", "If-None-Match", "Destination", "Overwrite", "Prefer", "Brief"}

// calendarReplyHeaders are Radicale's response headers worth carrying back.
var calendarReplyHeaders = []string{"Content-Type", "Content-Length", "ETag", "DAV", "Location", "Allow", "Last-Modified", "Preference-Applied"}

func (s *Server) calendarSecret() (string, error) {
	path := s.CalendarSecret
	if path == "" {
		path = DefaultCalendarSecret
	}
	b, err := os.ReadFile(path) //nolint:gosec // G304: the agent's own setting
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(string(b))
	if v == "" {
		return "", os.ErrNotExist
	}
	return v, nil
}

// calendarPath tells whether a path (Radicale's, without the panel's /cal) is the root or one of the mailbox's own: nothing climbs, nothing is encoded
// that could mean another place.
func calendarPath(path, mailbox string) bool {
	if path == "/" {
		return true
	}
	if !safePath(path) {
		return false
	}
	first, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	d, err := url.PathUnescape(first)
	return err == nil && strings.EqualFold(d, mailbox)
}

func (s *Server) serveCalendar(ctx context.Context, stream grpc.BidiStreamingServer[agentv1.TunnelMessage, agentv1.TunnelMessage], head *agentv1.TunnelMessage) error {
	mailbox := strings.ToLower(head.GetMailbox())
	if a, err := validate.Email(mailbox); err != nil || a != mailbox {
		return status.Error(codes.InvalidArgument, "mailbox")
	}
	if !slices.Contains(calendarMethods, head.GetMethod()) {
		return status.Error(codes.InvalidArgument, "method")
	}
	if !calendarPath(head.GetPath(), mailbox) {
		return status.Error(codes.PermissionDenied, "a path of another mailbox")
	}
	secret, err := s.calendarSecret()
	if err != nil {
		return status.Error(codes.NotFound, "calendars are not set up on this machine")
	}
	upstream := s.CalendarUpstream
	if upstream == "" {
		upstream = DefaultCalendarUpstream
	}
	return serveTunnel(ctx, stream, head, tunnelTarget{
		base: "http://" + upstream,
		dial: func(ctx context.Context) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", upstream)
		},
		reqHeaders:   calendarRequestHeaders,
		replyHeaders: calendarReplyHeaders,
		set: map[string]string{
			"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(mailbox+":"+secret)),
			"X-Script-Name": "/cal", // Radicale's links point under the panel's /cal
		},
		hasBody: func(m string) bool {
			return m != http.MethodGet && m != http.MethodHead && m != http.MethodOptions && m != http.MethodDelete
		},
	})
}

// safePath tells whether no segment of an escaped path climbs ("." or ".."), hides a slash, a backslash or a NUL in an escape, or holds a control
// character: a tunnelled path means only the place it says.
func safePath(path string) bool {
	for _, seg := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		low := strings.ToLower(seg)
		if strings.Contains(low, "%2f") || strings.Contains(low, "%5c") || strings.Contains(low, "%00") {
			return false
		}
		d, err := url.PathUnescape(seg)
		if err != nil || d == "." || d == ".." || strings.ContainsAny(d, "\r\n") || strings.ContainsRune(d, 0) || strings.ContainsRune(d, rune(92)) {
			return false
		}
	}
	return true
}
