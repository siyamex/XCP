package httpapi

import (
	"net/http"
	"time"

	"github.com/siyamex/XCP/internal/auth"
)

func (s *Server) health(w http.ResponseWriter, _ *http.Request) error {
	// Deliberately minimal: no version, so unauthenticated scanners learn nothing.
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	return nil
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type loginResponse struct {
	MFARequired        bool     `json:"mfa_required"`
	MFAMethods         []string `json:"mfa_methods"`
	MustChangePassword bool     `json:"must_change_password"`
	CSRFToken          string   `json:"csrf_token"`
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) error {
	var req loginRequest
	if err := decodeJSON(w, r, &req); err != nil {
		return err
	}
	res, err := s.Auth.Login(r.Context(), client(r), req.Username, req.Password)
	if err != nil {
		return err
	}
	// End the session this browser had before, instead of leaving it orphaned.
	if old, err := r.Cookie(s.cookieName); err == nil && old.Value != "" {
		_ = s.Auth.Logout(r.Context(), client(r), old.Value)
	}
	s.setSessionCookie(w, res.Token)
	writeJSON(w, http.StatusOK, loginResponse{
		MFARequired: res.MFARequired, MFAMethods: res.MFAMethods, MustChangePassword: res.MustChangePassword, CSRFToken: auth.CSRFToken(res.Token),
	})
	return nil
}

// requestReset mails a reset link (ADR-0205); 204 whether or not the login exists.
func (s *Server) requestReset(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Login string `json:"login"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		return err
	}
	if err := s.Auth.RequestReset(r.Context(), client(r), req.Login); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// confirmReset sets the new password with the link's token.
func (s *Server) confirmReset(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		return err
	}
	if err := s.Auth.ResetPassword(r.Context(), client(r), req.Token, req.Password); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// myEmail is the login's address and whether it was confirmed (ADR-0206).
func (s *Server) myEmail(w http.ResponseWriter, r *http.Request) error {
	st, err := s.Auth.Email(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, st)
	return nil
}

// changeEmail mails a link to the new address; it takes effect when the link is opened.
func (s *Server) changeEmail(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		return err
	}
	if err := s.Auth.ChangeEmail(r.Context(), client(r), principal(r), req.Password, req.Email); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// checkEmail mails a link that confirms the current address.
func (s *Server) checkEmail(w http.ResponseWriter, r *http.Request) error {
	if err := s.Auth.SendEmailCheck(r.Context(), client(r), principal(r)); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// confirmEmail opens a check link.
func (s *Server) confirmEmail(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Token string `json:"token"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		return err
	}
	if err := s.Auth.VerifyEmail(r.Context(), client(r), req.Token); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// myAccounts lists the hosting accounts a customer's login reaches (ADR-0207).
func (s *Server) myAccounts(w http.ResponseWriter, r *http.Request) error {
	list, err := s.Auth.MyAccounts(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": list})
	return nil
}

func (s *Server) linkAccount(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		return err
	}
	a, err := s.Auth.LinkAccount(r.Context(), client(r), principal(r), req.Username, req.Password)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, a)
	return nil
}

func (s *Server) switchAccount(w http.ResponseWriter, r *http.Request) error {
	if err := s.Auth.SwitchAccount(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) unlinkAccount(w http.ResponseWriter, r *http.Request) error {
	if err := s.Auth.UnlinkAccount(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type codeRequest struct {
	Code string `json:"code"`
}

func (s *Server) verify2FA(w http.ResponseWriter, r *http.Request) error {
	var req codeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		return err
	}
	if err := s.Auth.VerifyMFA(r.Context(), client(r), sessionToken(r), req.Code); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) error {
	if err := s.Auth.Logout(r.Context(), client(r), sessionToken(r)); err != nil {
		return err
	}
	s.clearSessionCookie(w)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type meResponse struct {
	ID                 string `json:"id"`
	Username           string `json:"username"`
	Role               string `json:"role"`
	Email              string `json:"email"`
	Locale             string `json:"locale"`
	TOTPEnabled        bool   `json:"totp_enabled"`
	Passkeys           bool   `json:"passkeys"` // the login has at least one
	MustChangePassword bool   `json:"must_change_password"`
	MFARequired        bool   `json:"mfa_enrollment_required"`
	ImpersonatorID     string `json:"impersonator_id,omitempty"`
	AccountID          string `json:"account_id,omitempty"` // a user login's hosting account
	CSRFToken          string `json:"csrf_token"`
	// SubUser: a sub-user of the account, shown as a customer (role user) with only these areas.
	SubUser     bool     `json:"sub_user,omitempty"`
	Permissions []string `json:"permissions,omitempty"`
	// StaffAreas: a staff login, an admin with only these areas (ADM-RSL-07).
	StaffAreas []string `json:"staff_areas,omitempty"`
	// Features: what the account's package allows, so the menu leaves the rest out; absent when it could not be read; empty when the package allows nothing.
	Features *[]string `json:"features,omitempty"`
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) error {
	p := principal(r)
	var features *[]string
	if p.Login.AccountID != "" && s.Plans != nil {
		if f, err := s.Plans.AccountFeatures(r.Context(), p.Login.AccountID); err == nil { // unread: the menu shows everything, the server still checks
			f = append([]string{}, f...)
			features = &f
		}
	}
	writeJSON(w, http.StatusOK, meResponse{
		ID: p.Login.ID, Username: p.Login.Username, Role: p.Login.Role, Email: p.Login.Email,
		Locale: p.Login.Locale, TOTPEnabled: p.Login.TOTPEnabled(), Passkeys: s.Auth.HasPasskeys(r.Context(), p.Login.ID), MustChangePassword: p.Login.MustChangePassword,
		MFARequired: s.Auth.MFAEnrollmentRequired(p.Login), ImpersonatorID: p.Session.ImpersonatorID, AccountID: p.Login.AccountID, CSRFToken: auth.CSRFToken(sessionToken(r)),
		SubUser: p.Login.IsSubUser(), Permissions: p.Login.Permissions, StaffAreas: p.Login.StaffAreas, Features: features,
	})
	return nil
}

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) error {
	var req changePasswordRequest
	if err := decodeJSON(w, r, &req); err != nil {
		return err
	}
	if err := s.Auth.ChangePassword(r.Context(), client(r), principal(r), req.CurrentPassword, req.NewPassword); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type passwordRequest struct {
	Password string `json:"password"`
}

func (s *Server) reauth(w http.ResponseWriter, r *http.Request) error {
	var req passwordRequest
	if err := decodeJSON(w, r, &req); err != nil {
		return err
	}
	if err := s.Auth.Reauth(r.Context(), client(r), principal(r), req.Password); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type sessionJSON struct {
	ID         string    `json:"id"`
	IP         string    `json:"ip"`
	UserAgent  string    `json:"user_agent"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	Current    bool      `json:"current"`
}

func (s *Server) listSessions(w http.ResponseWriter, r *http.Request) error {
	list, err := s.Auth.Sessions(r.Context(), principal(r))
	if err != nil {
		return err
	}
	items := make([]sessionJSON, 0, len(list))
	for _, x := range list {
		items = append(items, sessionJSON(x))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) revokeSession(w http.ResponseWriter, r *http.Request) error {
	if err := s.Auth.RevokeSession(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) setup2FA(w http.ResponseWriter, r *http.Request) error {
	setup, err := s.Auth.BeginTOTP(r.Context(), client(r), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]string{"secret": setup.Secret, "otpauth_uri": setup.URI})
	return nil
}

func (s *Server) confirm2FA(w http.ResponseWriter, r *http.Request) error {
	var req codeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		return err
	}
	codes, err := s.Auth.ConfirmTOTP(r.Context(), client(r), principal(r), req.Code)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"recovery_codes": codes})
	return nil
}

func (s *Server) disable2FA(w http.ResponseWriter, r *http.Request) error {
	var req passwordRequest
	if err := decodeJSON(w, r, &req); err != nil {
		return err
	}
	if err := s.Auth.DisableTOTP(r.Context(), client(r), principal(r), req.Password); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
