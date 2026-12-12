package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ossrs/go-oryx-lib/errors"
	"github.com/ossrs/go-oryx-lib/logger"
)

// Diagnostic access tokens. The platform previously had exactly one bearer secret: all-or-nothing,
// never expiring, and revocable only by rotating it for everyone. A short-lived, read-only token lets
// a local script or another agent inspect diagnostics without holding the root secret.
//
// Only the SHA-256 of a token is stored, so a Redis dump cannot be replayed. Expiry is enforced on
// every request; revocation deletes the record. Usage is audited without the token value.
const (
	// SRS_DIAG_TOKENS is a hash: sha256(token) -> JSON record.
	SRS_DIAG_TOKENS = "SRS_DIAG_TOKENS"
	// SRS_DIAG_TOKEN_USES keeps the most recent uses for the audit view.
	SRS_DIAG_TOKEN_USES = "SRS_DIAG_TOKEN_USES"

	diagTokenPrefix     = "diag-v1-"
	diagTokenMaxTTL     = 120
	diagTokenDefaultTTL = 30
	diagUsesMax         = 200
)

// diagReadablePaths is the complete read-only surface a diagnostic token may reach. Anything not
// listed is refused, so a leaked diagnostic token cannot change settings, rotate secrets, or control
// forwarding. Action-level restrictions are needed because several endpoints multiplex actions over
// one POST path.
var diagReadablePaths = map[string][]string{
	"/terraform/v1/mgmt/streams/query":     nil, // viewerEvents/events/uptime/ingest are read-only
	"/terraform/v1/mgmt/streams/fps":       nil,
	"/terraform/v1/mgmt/disk/query":        nil,
	"/terraform/v1/mgmt/gpu/query":         nil,
	"/terraform/v1/mgmt/srs/health/query":  nil,
	"/terraform/v1/mgmt/record/query":      nil,
	"/terraform/v1/mgmt/rtc/query":         nil,
	"/terraform/v1/mgmt/redis/query":       nil,
	"/terraform/v1/mgmt/callback/query":    nil,
	"/terraform/v1/mgmt/versions":          nil,
	"/terraform/v1/ffmpeg/forward/streams": nil,
	"/terraform/v1/ffmpeg/forward/secret":  {"", "alerts", "metrics", "sessions", "origin", "timing"},
}

// DiagTokenRecord is what the console lists; the token value is never stored.
type DiagTokenRecord struct {
	ID         string `json:"id"`
	Note       string `json:"note,omitempty"`
	CreatedAt  string `json:"createdAt"`
	ExpiresAt  string `json:"expiresAt"`
	Uses       int64  `json:"uses"`
	LastUsedAt string `json:"lastUsedAt,omitempty"`
	Active     bool   `json:"active"`
}

// DiagTokenUse is one audit line.
type DiagTokenUse struct {
	Time   string `json:"time"`
	ID     string `json:"id"`
	Path   string `json:"path"`
	Action string `json:"action,omitempty"`
	IP     string `json:"ip"`
}

func diagTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newDiagToken() (token, id string) {
	raw := strings.ReplaceAll(uuid.NewString(), "-", "")
	token = diagTokenPrefix + raw
	id = diagTokenHash(token)[:12]
	return
}

// diagPathAllowed reports whether a diagnostic token may call this path, and for multiplexed
// endpoints whether the action is a read. Empty action means "query" on those endpoints.
func diagPathAllowed(path, action string) bool {
	actions, ok := diagReadablePaths[path]
	if !ok {
		return false
	}
	if actions == nil {
		return true
	}
	if action == "" {
		action = "query"
	}
	for _, a := range actions {
		if a == "" {
			a = "query"
		}
		if a == action {
			return true
		}
	}
	return false
}

// createDiagToken issues a token and stores only its hash.
func createDiagToken(ctx context.Context, ttlMinutes int, note string) (string, *DiagTokenRecord, error) {
	if rdb == nil {
		return "", nil, errors.New("redis not available")
	}
	if ttlMinutes <= 0 {
		ttlMinutes = diagTokenDefaultTTL
	}
	if ttlMinutes > diagTokenMaxTTL {
		ttlMinutes = diagTokenMaxTTL
	}
	note = strings.TrimSpace(note)
	if len(note) > 120 {
		note = note[:120]
	}

	token, id := newDiagToken()
	now := time.Now()
	rec := &DiagTokenRecord{
		ID:        id,
		Note:      note,
		CreatedAt: now.Format(time.RFC3339),
		ExpiresAt: now.Add(time.Duration(ttlMinutes) * time.Minute).Format(time.RFC3339),
		Active:    true,
	}
	body, err := json.Marshal(rec)
	if err != nil {
		return "", nil, errors.Wrapf(err, "marshal diag token")
	}
	if err := rdb.HSet(ctx, SRS_DIAG_TOKENS, diagTokenHash(token), string(body)).Err(); err != nil {
		return "", nil, errors.Wrapf(err, "hset diag token")
	}
	logger.Tf(ctx, "create diag token id=%v ttl=%vm note=%vB", id, ttlMinutes, len(note))
	return token, rec, nil
}

// verifyDiagToken checks presence, expiry and scope, and records the use.
func verifyDiagToken(ctx context.Context, token, path, action, ip string) error {
	if rdb == nil || !strings.HasPrefix(token, diagTokenPrefix) {
		return errors.New("invalid diagnostic token")
	}
	raw, err := rdb.HGet(ctx, SRS_DIAG_TOKENS, diagTokenHash(token)).Result()
	if err != nil {
		return errors.New("invalid diagnostic token")
	}
	var rec DiagTokenRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return errors.New("invalid diagnostic token")
	}
	exp, err := time.Parse(time.RFC3339, rec.ExpiresAt)
	if err != nil || time.Now().After(exp) {
		_ = rdb.HDel(ctx, SRS_DIAG_TOKENS, diagTokenHash(token)).Err()
		return errors.New("diagnostic token expired")
	}
	if !diagPathAllowed(path, action) {
		return errors.Errorf("diagnostic token is read-only, %v %v denied", path, action)
	}

	rec.Uses++
	rec.LastUsedAt = time.Now().Format(time.RFC3339)
	if b, merr := json.Marshal(&rec); merr == nil {
		_ = rdb.HSet(ctx, SRS_DIAG_TOKENS, diagTokenHash(token), string(b)).Err()
	}
	if b, merr := json.Marshal(&DiagTokenUse{
		Time: rec.LastUsedAt, ID: rec.ID, Path: path, Action: action, IP: ip,
	}); merr == nil {
		_ = rdb.LPush(ctx, SRS_DIAG_TOKEN_USES, string(b)).Err()
		_ = rdb.LTrim(ctx, SRS_DIAG_TOKEN_USES, 0, diagUsesMax-1).Err()
	}
	return nil
}

func listDiagTokens(ctx context.Context) ([]*DiagTokenRecord, error) {
	if rdb == nil {
		return nil, nil
	}
	all, err := rdb.HGetAll(ctx, SRS_DIAG_TOKENS).Result()
	if err != nil {
		return nil, errors.Wrapf(err, "hgetall diag tokens")
	}
	now := time.Now()
	out := make([]*DiagTokenRecord, 0, len(all))
	for _, raw := range all {
		var rec DiagTokenRecord
		if json.Unmarshal([]byte(raw), &rec) != nil {
			continue
		}
		exp, _ := time.Parse(time.RFC3339, rec.ExpiresAt)
		rec.Active = now.Before(exp)
		out = append(out, &rec)
	}
	return out, nil
}

func revokeDiagTokens(ctx context.Context, id string, all bool) (int64, error) {
	if rdb == nil {
		return 0, errors.New("redis not available")
	}
	if all {
		n, err := rdb.HLen(ctx, SRS_DIAG_TOKENS).Result()
		if err != nil {
			return 0, errors.Wrapf(err, "hlen diag tokens")
		}
		return n, rdb.Del(ctx, SRS_DIAG_TOKENS).Err()
	}

	records, err := rdb.HGetAll(ctx, SRS_DIAG_TOKENS).Result()
	if err != nil {
		return 0, errors.Wrapf(err, "hgetall diag tokens")
	}
	var removed int64
	for hash, raw := range records {
		var rec DiagTokenRecord
		if json.Unmarshal([]byte(raw), &rec) != nil || rec.ID != id {
			continue
		}
		if err := rdb.HDel(ctx, SRS_DIAG_TOKENS, hash).Err(); err != nil {
			return removed, errors.Wrapf(err, "hdel diag token")
		}
		removed++
	}
	return removed, nil
}

func listDiagTokenUses(ctx context.Context) []*DiagTokenUse {
	if rdb == nil {
		return nil
	}
	raw, err := rdb.LRange(ctx, SRS_DIAG_TOKEN_USES, 0, 49).Result()
	if err != nil {
		return nil
	}
	out := make([]*DiagTokenUse, 0, len(raw))
	for _, item := range raw {
		var u DiagTokenUse
		if json.Unmarshal([]byte(item), &u) == nil {
			out = append(out, &u)
		}
	}
	return out
}

// requestBearerToken returns the token from the Authorization header, or the body token when the
// header is absent. It mirrors what Authenticate accepts.
func requestBearerToken(r *http.Request, bodyToken string) string {
	if auth := r.Header.Get("Authorization"); auth != "" {
		parts := strings.Split(auth, " ")
		if len(parts) == 2 && strings.ToLower(parts[0]) == "bearer" {
			return parts[1]
		}
	}
	return bodyToken
}

// diagRequestBodyAction reads the action field of a multiplexed endpoint without consuming the body.
func diagRequestBodyAction(body []byte) string {
	var parsed struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(body, &parsed) == nil {
		return parsed.Action
	}
	return ""
}

func requestIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// authenticateDiagToken is called by the auth middleware only after the root secret failed.
func authenticateDiagToken(ctx context.Context, r *http.Request, token string, body []byte) error {
	if !strings.HasPrefix(token, diagTokenPrefix) {
		return errors.New("not a diagnostic token")
	}
	action := diagRequestBodyAction(body)
	if err := verifyDiagToken(ctx, token, r.URL.Path, action, requestIP(r)); err != nil {
		logger.Wf(ctx, "diagnostic token rejected path=%v action=%v err=%v", r.URL.Path, action, err)
		return err
	}
	logger.Tf(ctx, "diagnostic token accepted path=%v action=%v", r.URL.Path, action)
	return nil
}
