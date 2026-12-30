package service

import (
	"context"
	"errors"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
)

const (
	// PasswordMinLength is the shortest password an account may choose.
	// Signing in with a shorter one that was chosen earlier still works.
	PasswordMinLength = 8
	// bcrypt reads no more than 72 bytes of a password.
	passwordMaxBytes = 72
)

// ValidNewPassword reports whether an account may choose the password.
func ValidNewPassword(password string) bool {
	return utf8.RuneCountInString(password) >= PasswordMinLength && len(password) <= passwordMaxBytes
}

// SendPasswordCodeEmail mails the code that confirms a new password.
func (s *AuthService) SendPasswordCodeEmail(ctx context.Context, email, code, locale string) error {
	if s.emailService == nil {
		return ErrServiceUnavailable
	}
	cfg, err := s.emailService.GetSMTPConfig(ctx)
	if err != nil {
		return err
	}
	message, err := buildPasswordEmail(cfg, email, code, locale)
	if err != nil {
		return err
	}
	return s.emailService.sendSMTPMessage(cfg, message)
}

// SetVerifiedPassword is called only after the mailbox of the account was
// proven again with a code. An account opened by a code or by GitHub or Google
// holds a random password nobody knows, so there is no old one to ask for.
//
// The sign-in tokens of an account are bound to its password: every session
// it had, on the site and in the desktop, ends here. The caller signs the
// page that asked back in.
func (s *AuthService) SetVerifiedPassword(ctx context.Context, userID int64, password string) (*User, error) {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, ErrServiceUnavailable
	}
	if !user.IsActive() {
		return nil, ErrUserNotActive
	}
	if err = user.SetPassword(password); err != nil {
		return nil, ErrServiceUnavailable
	}
	if err = s.userRepo.Update(ctx, user, UserUpdateFields{PasswordHash: true}); err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Database error setting password for user %d: %v", user.ID, err)
		return nil, ErrServiceUnavailable
	}
	if err = s.RevokeAllUserSessions(ctx, user.ID); err != nil {
		// The access tokens of those sessions stopped working with the old password.
		logger.LegacyPrintf("service.auth", "[Auth] Failed to revoke refresh tokens for user %d: %v", user.ID, err)
	}
	return user, nil
}
