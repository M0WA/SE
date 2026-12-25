package restapi

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

// minUserPasswordLength is enforced on creation and reset -- a floor
// against trivially guessable passwords, not a full strength policy.
const minUserPasswordLength = 8

// maxUserPasswordLength mirrors bcrypt's own hard limit (>72 bytes) --
// checked here so an over-long password gets a clean 400, not bcrypt's own 500.
const maxUserPasswordLength = 72

// msgUserNotFound is the shared 404 body for every user-lookup path,
// mirroring msgAgentNotFound/msgMCPServerNotFound in admin.go.
const msgUserNotFound = "user not found"

// validateUserPassword enforces min/max length, shared by account
// creation and a password reset.
func validateUserPassword(w http.ResponseWriter, password string) bool {
	if len(password) < minUserPasswordLength {
		http.Error(w, "password must be at least 8 characters", http.StatusBadRequest)
		return false
	}
	if len(password) > maxUserPasswordLength {
		http.Error(w, "password must be at most 72 bytes", http.StatusBadRequest)
		return false
	}
	return true
}

// userResponse is the wire shape for a domain.User -- PasswordHash is never
// included anywhere. CustomPrompt is included, unlike accountResponse
// (account.go), so the admin edit subpage can view/change it on a user's behalf.
type userResponse struct {
	ID           string    `json:"id"`
	Username     string    `json:"username"`
	IsAdmin      bool      `json:"is_admin"`
	CustomPrompt string    `json:"custom_prompt"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

func toUserResponse(u domain.User) userResponse {
	return userResponse{ID: u.ID, Username: u.Username, IsAdmin: u.IsAdmin, CustomPrompt: u.CustomPrompt, CreatedAt: u.CreatedAt, UpdatedAt: u.UpdatedAt}
}

// createUserRequest's CustomPrompt is a plain string, not a pointer like
// updateUserRequest's -- no "omitted vs explicitly empty" ambiguity on a new row.
type createUserRequest struct {
	Username     string `json:"username"`
	Password     string `json:"password"`
	IsAdmin      bool   `json:"is_admin"`
	CustomPrompt string `json:"custom_prompt"`
}

// updateUserRequest uses pointer fields for the same reason
// updateAccountRequest does: "omitted" vs "cleared to empty"/"cleared to
// false" must be distinguishable for CustomPrompt/IsAdmin, and an invalid
// Password is rejected (400), never ignored. Username is never editable --
// a User's ID is minted from it at creation (domain.NewUserID), so
// renaming would orphan the ID sessions/logs still reference.
type updateUserRequest struct {
	Password     *string `json:"password"`
	IsAdmin      *bool   `json:"is_admin"`
	CustomPrompt *string `json:"custom_prompt"`
}

// handleAdminUsers lists (GET) or creates (POST) accounts, admin and
// regular alike, mirroring handleAdminMCPServers' style closely.
func (h *Handler) handleAdminUsers(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, h.users != nil, "users") {
		return
	}
	switch r.Method {
	case http.MethodGet:
		users, err := h.users.ListUsers(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, mapSlice(users, toUserResponse))
	case http.MethodPost:
		h.handleCreateUser(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Handler) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeJSON[createUserRequest](w, r)
	if !ok {
		return
	}
	username := strings.TrimSpace(req.Username)
	if username == "" {
		http.Error(w, "username must not be empty", http.StatusBadRequest)
		return
	}
	if !validateUserPassword(w, req.Password) {
		return
	}
	if len(req.CustomPrompt) > maxCustomPromptLength {
		http.Error(w, "custom prompt too long", http.StatusBadRequest)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	existing, err := h.users.ListUsers(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	existingIDs := existingIDSet(existing, func(u domain.User) string { return u.ID })
	now := time.Now().UTC()
	u := domain.User{
		ID: domain.NewUserID(username, existingIDs), Username: username,
		PasswordHash: string(hash), IsAdmin: req.IsAdmin, CustomPrompt: req.CustomPrompt, CreatedAt: now, UpdatedAt: now,
	}
	if err := h.users.CreateUser(r.Context(), u); err != nil {
		if errors.Is(err, ports.ErrUsernameTaken) {
			http.Error(w, "username already taken", http.StatusConflict)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, toUserResponse(u))
}

// handleAdminGetUser returns one user by ID (never the password), backing
// the admin per-user edit subpage.
func (h *Handler) handleAdminGetUser(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, h.users != nil, "users") {
		return
	}
	u, err := h.users.GetUser(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, ports.ErrUserNotFound) {
			http.Error(w, msgUserNotFound, http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, toUserResponse(u))
}

// handleAdminUpdateUser lets an admin reset another account's password,
// is_admin flag, and/or custom_prompt on its behalf (username never
// editable). Loads the existing row first and only changes fields present
// in the request.
func (h *Handler) handleAdminUpdateUser(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, h.users != nil, "users") {
		return
	}
	req, ok := decodeJSON[updateUserRequest](w, r)
	if !ok {
		return
	}
	if req.CustomPrompt != nil && len(*req.CustomPrompt) > maxCustomPromptLength {
		http.Error(w, "custom prompt too long", http.StatusBadRequest)
		return
	}
	var passwordHash string
	if req.Password != nil {
		if !validateUserPassword(w, *req.Password) {
			return
		}
		hashed, err := bcrypt.GenerateFromPassword([]byte(*req.Password), bcrypt.DefaultCost)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		passwordHash = string(hashed)
	}

	id := r.PathValue("id")
	existing, err := h.users.GetUser(r.Context(), id)
	if err != nil {
		if errors.Is(err, ports.ErrUserNotFound) {
			http.Error(w, msgUserNotFound, http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	existing, isDemotion := applyUserUpdateRequest(existing, req, passwordHash)
	if isDemotion {
		if err := h.refuseIfLastAdmin(w, r); err != nil {
			return
		}
	}
	err = h.users.UpdateUser(r.Context(), existing)
	if !h.revokeSessionsAfterDemotion(w, r, id, isDemotion, err) {
		return
	}
	respondOrNotFound(w, err, ports.ErrUserNotFound, msgUserNotFound, toUserResponse(existing))
}

// applyUserUpdateRequest copies every field req actually sets onto existing
// (username is never editable, so it's left alone) and reports whether this
// update is a demotion (an existing admin losing IsAdmin) -- computed from
// existing's PRE-update value, before IsAdmin itself is overwritten below.
func applyUserUpdateRequest(existing domain.User, req updateUserRequest, passwordHash string) (domain.User, bool) {
	if req.Password != nil {
		existing.PasswordHash = passwordHash
	}
	if req.CustomPrompt != nil {
		existing.CustomPrompt = *req.CustomPrompt
	}
	isDemotion := req.IsAdmin != nil && existing.IsAdmin && !*req.IsAdmin
	if req.IsAdmin != nil {
		existing.IsAdmin = *req.IsAdmin
	}
	existing.UpdatedAt = time.Now().UTC()
	return existing, isDemotion
}

// revokeSessionsAfterDemotion revokes userID's live sessions once its
// UpdateUser call has actually succeeded as a demotion -- split out of
// handleAdminUpdateUser to keep that handler's own cognitive complexity
// down. A demoted admin's existing sessions were minted with role=admin,
// snapshotted at login and never re-checked against the live users row per
// request (see ports.SessionStore) -- revoke them now so a session opened
// before the demotion can't keep acting as an admin until it naturally
// expires. Returns false (having already written the response) only on a
// revoke failure; true otherwise, including every case that isn't actually
// a successful demotion.
func (h *Handler) revokeSessionsAfterDemotion(w http.ResponseWriter, r *http.Request, userID string, isDemotion bool, updateErr error) bool {
	if updateErr != nil || !isDemotion {
		return true
	}
	if err := h.sessions.RevokeSessionsForUser(r.Context(), userID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return false
	}
	return true
}

func (h *Handler) handleAdminDeleteUser(w http.ResponseWriter, r *http.Request) {
	if !requireConfigured(w, h.users != nil, "users") {
		return
	}
	id := r.PathValue("id")
	existing, err := h.users.GetUser(r.Context(), id)
	if err != nil {
		if errors.Is(err, ports.ErrUserNotFound) {
			http.Error(w, msgUserNotFound, http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if existing.IsAdmin {
		if err := h.refuseIfLastAdmin(w, r); err != nil {
			return
		}
	}
	err = h.users.DeleteUser(r.Context(), id)
	// Unconditionally revoke the deleted user's sessions, admin or not --
	// a session's userID is only ever resolved against the users row at
	// login (see ports.SessionStore), so a still-live session for a
	// deleted account would otherwise keep authenticating requests for a
	// user row that no longer exists.
	if err == nil {
		if revokeErr := h.sessions.RevokeSessionsForUser(r.Context(), id); revokeErr != nil {
			http.Error(w, revokeErr.Error(), http.StatusInternalServerError)
			return
		}
	}
	respondOrNotFound(w, err, ports.ErrUserNotFound, msgUserNotFound, map[string]bool{"ok": true})
}

// refuseIfLastAdmin writes a 400 and returns a non-nil error if there is
// currently only one IsAdmin=true row left -- called only once the caller
// has already confirmed the row being demoted/deleted is itself an admin,
// so "only one left" means "this would remove the last one": a demotion or
// deletion that would otherwise lock every admin route (and this same
// page) forever, with no admin session left to undo it from. Any other
// error listing users is surfaced as 500 the same way the rest of this
// file does.
func (h *Handler) refuseIfLastAdmin(w http.ResponseWriter, r *http.Request) error {
	users, err := h.users.ListUsers(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return err
	}
	admins := 0
	for _, u := range users {
		if u.IsAdmin {
			admins++
		}
	}
	if admins <= 1 {
		err := errors.New("cannot remove the last remaining admin account")
		http.Error(w, err.Error(), http.StatusBadRequest)
		return err
	}
	return nil
}
