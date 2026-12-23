package operations

import "context"

func (s *Service) CheckCredential(ctx context.Context, target CredentialTarget, revision string) error {
	file, err := s.authFile(ctx, target)
	if err != nil {
		return err
	}
	return s.checkRevision(file, revision)
}
