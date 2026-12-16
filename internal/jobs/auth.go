package jobs

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"google.golang.org/api/idtoken"
)

// Verifier decides whether a call to the job endpoint is allowed. The endpoint
// sits on the public service next to the user API, so it cannot lean on the
// platform to keep strangers out: it checks every call itself.
type Verifier interface {
	Verify(ctx context.Context, r *http.Request) error
}

var errUnauthorized = errors.New("unauthorized")

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, "Bearer ") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
}

// OIDC accepts the Google-signed token that Cloud Tasks and Cloud Scheduler
// attach, when it is for this service and from the one allowed account.
type OIDC struct {
	audience       string
	serviceAccount string
	validate       func(ctx context.Context, token, audience string) (*idtoken.Payload, error)
}

// NewOIDC returns a verifier for tokens with the given audience, signed for
// serviceAccount.
func NewOIDC(audience, serviceAccount string) *OIDC {
	return &OIDC{audience: audience, serviceAccount: serviceAccount, validate: idtoken.Validate}
}

func (o *OIDC) Verify(ctx context.Context, r *http.Request) error {
	token := bearer(r)
	if token == "" {
		return errUnauthorized
	}
	payload, err := o.validate(ctx, token, o.audience)
	if err != nil {
		return errUnauthorized
	}
	email, _ := payload.Claims["email"].(string)
	verified, _ := payload.Claims["email_verified"].(bool)
	if !verified || !strings.EqualFold(email, o.serviceAccount) {
		return errUnauthorized
	}
	return nil
}

// Token accepts one shared secret. It is for local runs only; configuration
// refuses it when APP_ENV is production.
type Token struct{ token string }

// NewToken returns a verifier for the shared secret.
func NewToken(token string) *Token { return &Token{token: token} }

func (t *Token) Verify(_ context.Context, r *http.Request) error {
	got := bearer(r)
	if got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(t.token)) != 1 {
		return errUnauthorized
	}
	return nil
}

// Middleware rejects calls the verifier does not accept. It answers 404 so the
// route is not advertised to anyone probing the public service.
func Middleware(v Verifier, log *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		if err := v.Verify(c.Request.Context(), c.Request); err != nil {
			log.Warn("job endpoint: rejected call", zap.String("remote", c.ClientIP()))
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		c.Next()
	}
}
