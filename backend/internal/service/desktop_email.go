package service

import (
	"context"
	"errors"
	"strings"
)

// LoginEmailAvailable reports transport readiness without exposing SMTP settings.
func (s *AuthService) LoginEmailAvailable(ctx context.Context) bool {
	if s.emailService == nil {
		return false
	}
	cfg, err := s.emailService.GetSMTPConfig(ctx)
	return err == nil && cfg != nil && cfg.From != ""
}

func (s *AuthService) SendDesktopLoginEmail(ctx context.Context, email, code, locale string) error {
	if s.emailService == nil {
		return ErrServiceUnavailable
	}
	cfg, err := s.emailService.GetSMTPConfig(ctx)
	if err != nil {
		return err
	}
	message, err := buildLoginEmail(cfg, email, code, locale)
	if err != nil {
		return err
	}
	return s.emailService.sendSMTPMessage(cfg, message)
}

// ResolveDesktopEmail is called only after consuming an independent mailbox proof.
func (s *AuthService) ResolveDesktopEmail(ctx context.Context, email, invitation, affiliate string, allowNew bool) (*User, error) {
	user, err := s.userRepo.GetByEmail(ctx, email)
	if err == nil {
		if !strings.EqualFold(strings.TrimSpace(user.Email), email) {
			return nil, ErrInvalidCredentials
		}
		return user, nil
	}
	if !errors.Is(err, ErrUserNotFound) {
		return nil, ErrServiceUnavailable
	}
	if !allowNew {
		return nil, ErrRegDisabled
	}
	if err := s.validateRegistrationEmailPolicy(ctx, email); err != nil {
		return nil, err
	}
	password, err := randomHexString(32)
	if err != nil {
		return nil, ErrServiceUnavailable
	}
	user, err = s.registerEmailUser(ctx, email, password, "", "", invitation, affiliate, true)
	if errors.Is(err, ErrEmailExists) {
		existing, loadErr := s.userRepo.GetByEmail(ctx, email)
		if loadErr == nil && strings.EqualFold(strings.TrimSpace(existing.Email), email) {
			return existing, nil
		}
	}
	return user, err
}
