package auth

import (
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

var (
	// ErrInvalidToken is returned when a token is invalid
	ErrInvalidToken = errors.New("invalid token")

	// ErrTokenExpired is returned when a token has expired
	ErrTokenExpired = errors.New("token has expired")

	// DefaultExpiration is the default token expiration time (24 hours)
	DefaultExpiration = 24 * time.Hour

	// DefaultIssuer is the default token issuer
	DefaultIssuer = "perseus-api"
)

// Claims represents the JWT claims
// type Claims struct {
// 	UserID string `json:"user_id"`
// 	Role   string `json:"role"`
// 	jwt.RegisteredClaims
// }

// GenerateToken generates a new JWT token for the given user ID and role
func GenerateToken(userID, role string) (string, error) {
	if userID == "" || role == "" {
		return "", errors.New("user ID and role are required")
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"user_id": userID,
		"role":    role,
		"exp":     time.Now().Add(DefaultExpiration).Unix(),
		"iss":     DefaultIssuer,
	})

	// In a real application, you should use a secure secret key from configuration
	secret := []byte("your-secret-key") // TODO: Move to configuration
	return token.SignedString(secret)
}

// ParseToken parses and validates a JWT token
func ParseToken(tokenString string) (jwt.MapClaims, error) {
	token, err := jwt.Parse(tokenString, func(token *jwt.Token) (interface{}, error) {
		// Validate the signing method
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
		}

		// In a real application, you should get the secret key from configuration
		return []byte("your-secret-key"), nil // TODO: Move to configuration
	})

	if err != nil {
		if errors.Is(err, jwt.ErrTokenMalformed) {
			return nil, ErrInvalidToken
		} else if errors.Is(err, jwt.ErrTokenExpired) || errors.Is(err, jwt.ErrTokenNotValidYet) {
			return nil, ErrTokenExpired
		}
		return nil, err
	}

	if claims, ok := token.Claims.(jwt.MapClaims); ok && token.Valid {
		return claims, nil
	}

	return nil, ErrInvalidToken
}

// LoadPrivateKey is a placeholder for loading a private key
