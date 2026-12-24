package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/secret"
)

func TestRepositoryCreateInitAndAttach(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()

	initRepo, err := s.CreateRepository(ctx, CreateRepositoryParams{
		Name:     "primary",
		Type:     RepoTypeLocal,
		Location: "/srv/restic/primary",
		Origin:   RepoOriginInit,
		Password: []byte("init-password"),
	})
	if err != nil {
		t.Fatalf("CreateRepository(init) error = %v", err)
	}
	if initRepo.Origin != RepoOriginInit {
		t.Fatalf("Origin = %q, want init", initRepo.Origin)
	}
	if initRepo.ManagedBy != DefaultManagedBy {
		t.Fatalf("ManagedBy = %q, want %q", initRepo.ManagedBy, DefaultManagedBy)
	}
	if initRepo.ID == "" {
		t.Fatal("ID must not be empty")
	}
	if initRepo.CreatedAt.IsZero() || initRepo.UpdatedAt.IsZero() {
		t.Fatal("timestamps must be set")
	}

	attached, err := s.CreateRepository(ctx, CreateRepositoryParams{
		Name:      "adopted",
		Type:      RepoTypeLocal,
		Location:  "/mnt/backup/existing-restic-repo",
		Origin:    RepoOriginAttach,
		ManagedBy: "gitops",
		Password:  []byte("existing-password"),
	})
	if err != nil {
		t.Fatalf("CreateRepository(attach) error = %v", err)
	}
	if attached.Origin != RepoOriginAttach {
		t.Fatalf("Origin = %q, want attach", attached.Origin)
	}
	if attached.ManagedBy != "gitops" {
		t.Fatalf("ManagedBy = %q, want gitops", attached.ManagedBy)
	}

	rest, err := s.CreateRepository(ctx, CreateRepositoryParams{
		Name:     "offsite",
		Type:     RepoTypeREST,
		Location: "https://restic.example.com/drey/",
		Origin:   RepoOriginInit,
		Password: []byte("rest-password"),
	})
	if err != nil {
		t.Fatalf("CreateRepository(rest) error = %v", err)
	}
	if rest.Type != RepoTypeREST {
		t.Fatalf("Type = %q, want rest", rest.Type)
	}
}

func TestRepositoryCreateValidation(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	valid := CreateRepositoryParams{
		Name:     "valid",
		Type:     RepoTypeLocal,
		Location: "/srv/restic/valid",
		Origin:   RepoOriginInit,
		Password: []byte("password"),
	}
	tests := map[string]struct {
		mutate func(*CreateRepositoryParams)
		want   error
	}{
		"empty name":     {func(p *CreateRepositoryParams) { p.Name = "  " }, ErrInvalid},
		"bad type":       {func(p *CreateRepositoryParams) { p.Type = "s3" }, ErrInvalid},
		"empty location": {func(p *CreateRepositoryParams) { p.Location = " " }, ErrInvalid},
		"bad origin":     {func(p *CreateRepositoryParams) { p.Origin = "adopt" }, ErrInvalid},
		"empty password": {func(p *CreateRepositoryParams) { p.Password = nil }, ErrInvalid},
		"duplicate name": {func(p *CreateRepositoryParams) {}, ErrConflict},
	}
	if _, err := s.CreateRepository(ctx, valid); err != nil {
		t.Fatalf("CreateRepository(valid) error = %v", err)
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			params := valid
			tc.mutate(&params)
			if _, err := s.CreateRepository(ctx, params); !errors.Is(err, tc.want) {
				t.Fatalf("CreateRepository() error = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestRepositoryRequiresSecretKey(t *testing.T) {
	t.Parallel()
	s, err := Open(context.Background(), testDBPath(t))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer s.Close()

	_, err = s.CreateRepository(context.Background(), CreateRepositoryParams{
		Name:     "no-key",
		Type:     RepoTypeLocal,
		Location: "/srv/restic/no-key",
		Origin:   RepoOriginInit,
		Password: []byte("password"),
	})
	if !errors.Is(err, ErrNoSecretKey) {
		t.Fatalf("CreateRepository() without key error = %v, want ErrNoSecretKey", err)
	}

	// A Store opened without a key can still read rows, but re-sealing a
	// password must fail instead of silently writing plaintext.
	if _, err := s.db.ExecContext(context.Background(), `INSERT INTO repositories
		(id, name, type, location, managed_by, origin, password_ciphertext, created_at, updated_at)
		VALUES ('raw-id', 'no-key-row', 'local', '/srv/restic/no-key-row', 'ui', 'init', x'00', 0, 0)`); err != nil {
		t.Fatalf("raw insert error = %v", err)
	}
	if _, err := s.UpdateRepository(context.Background(), "raw-id", UpdateRepositoryParams{
		Password: []byte("new-password"),
	}); !errors.Is(err, ErrNoSecretKey) {
		t.Fatalf("UpdateRepository(password) without key error = %v, want ErrNoSecretKey", err)
	}
}

func TestRepositoryPasswordIsSealed(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	const plaintext = "super-secret-restic-password"

	repository, err := s.CreateRepository(ctx, CreateRepositoryParams{
		Name:     "sealed",
		Type:     RepoTypeLocal,
		Location: "/srv/restic/sealed",
		Origin:   RepoOriginInit,
		Password: []byte(plaintext),
	})
	if err != nil {
		t.Fatalf("CreateRepository() error = %v", err)
	}
	if len(repository.Password) == 0 {
		t.Fatal("stored password ciphertext is empty")
	}
	if strings.Contains(string(repository.Password), plaintext) {
		t.Fatal("stored password contains plaintext")
	}

	var raw []byte
	if err := s.db.QueryRowContext(ctx, `SELECT password_ciphertext FROM repositories WHERE id = ?`,
		repository.ID).Scan(&raw); err != nil {
		t.Fatalf("read raw ciphertext error = %v", err)
	}
	if strings.Contains(string(raw), plaintext) {
		t.Fatal("database row contains plaintext password")
	}
	decrypted, err := s.key.DecryptWithContext(repository.Password, repositoryPasswordPurpose, repository.ID)
	if err != nil {
		t.Fatalf("DecryptWithContext() error = %v", err)
	}
	if string(decrypted) != plaintext {
		t.Fatalf("Decrypt() = %q, want %q", decrypted, plaintext)
	}

	// Sealing is randomised: the same plaintext must not produce the same blob.
	for i := 0; i < 2; i++ {
		other, err := s.key.EncryptWithContext([]byte(plaintext), repositoryPasswordPurpose, repository.ID)
		if err != nil {
			t.Fatalf("Encrypt() error = %v", err)
		}
		if string(other) == string(repository.Password) {
			t.Fatal("ciphertext reused for identical plaintext")
		}
	}

	if rendered := fmt.Sprintf("%+v", *repository); strings.Contains(rendered, plaintext) {
		t.Fatalf("repository rendering leaks the password: %q", rendered)
	}
	if rendered := fmt.Sprintf("%+v", repository.Password); strings.Contains(rendered, plaintext) {
		t.Fatalf("ciphertext rendering leaks the password: %q", rendered)
	}
}

func TestRepositoryPasswordCiphertextIsBoundToRow(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	first := createTestRepo(t, s, "bound-first")
	second := createTestRepo(t, s, "bound-second")

	if _, err := s.key.DecryptWithContext(first.Password, repositoryPasswordPurpose, second.ID); !errors.Is(err, secret.ErrDecrypt) {
		t.Fatalf("DecryptWithContext(cross-row) error = %v, want secret.ErrDecrypt", err)
	}

	// Simulate a direct database transplant: copy first's ciphertext into
	// second's row. Opening it with second's id must fail authentication.
	if _, err := s.db.ExecContext(ctx, `UPDATE repositories SET password_ciphertext = ? WHERE id = ?`,
		[]byte(first.Password), second.ID); err != nil {
		t.Fatalf("transplant ciphertext error = %v", err)
	}
	moved, err := s.GetRepository(ctx, second.ID)
	if err != nil {
		t.Fatalf("GetRepository(second) error = %v", err)
	}
	if string(moved.Password) != string(first.Password) {
		t.Fatal("fixture did not transplant the ciphertext")
	}
	if _, err := s.key.DecryptWithContext(moved.Password, repositoryPasswordPurpose, moved.ID); !errors.Is(err, secret.ErrDecrypt) {
		t.Fatalf("DecryptWithContext(transplanted) error = %v, want secret.ErrDecrypt", err)
	}

	plaintext, err := s.key.DecryptWithContext(first.Password, repositoryPasswordPurpose, first.ID)
	if err != nil {
		t.Fatalf("DecryptWithContext(original) error = %v", err)
	}
	if string(plaintext) != "correct horse battery staple" {
		t.Fatalf("DecryptWithContext(original) = %q", plaintext)
	}
}

func TestRepositoryGetByNameAndList(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()

	first := createTestRepo(t, s, "zeta")
	second := createTestRepo(t, s, "alpha")

	got, err := s.GetRepository(ctx, first.ID)
	if err != nil {
		t.Fatalf("GetRepository() error = %v", err)
	}
	if got.Name != "zeta" {
		t.Fatalf("GetRepository().Name = %q, want zeta", got.Name)
	}

	byName, err := s.GetRepositoryByName(ctx, " alpha ")
	if err != nil {
		t.Fatalf("GetRepositoryByName() error = %v", err)
	}
	if byName.ID != second.ID {
		t.Fatalf("GetRepositoryByName().ID = %q, want %q", byName.ID, second.ID)
	}

	repositories, err := s.ListRepositories(ctx)
	if err != nil {
		t.Fatalf("ListRepositories() error = %v", err)
	}
	if len(repositories) != 2 {
		t.Fatalf("ListRepositories() len = %d, want 2", len(repositories))
	}
	if repositories[0].Name != "alpha" || repositories[1].Name != "zeta" {
		t.Fatalf("ListRepositories() order = %q, %q, want alpha, zeta",
			repositories[0].Name, repositories[1].Name)
	}

	if _, err := s.GetRepository(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetRepository(missing) error = %v, want ErrNotFound", err)
	}
	if _, err := s.GetRepositoryByName(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetRepositoryByName(missing) error = %v, want ErrNotFound", err)
	}
}

func TestRepositoryUpdate(t *testing.T) {
	t.Parallel()
	frozen := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	clock := frozen
	s := openTestStore(t, WithClock(func() time.Time { return clock }))
	ctx := context.Background()

	repository := createTestRepo(t, s, "before")
	originalCiphertext := string(repository.Password)
	clock = frozen.Add(time.Hour)

	name := "after"
	// Local repository locations are immutable; an identical normalized value
	// is accepted as a no-op while the stored location stays unchanged.
	location := "/srv/restic//before/"
	managedBy := "gitops"
	updated, err := s.UpdateRepository(ctx, repository.ID, UpdateRepositoryParams{
		Name:      &name,
		Location:  &location,
		ManagedBy: &managedBy,
		Password:  []byte("rotated-password"),
	})
	if err != nil {
		t.Fatalf("UpdateRepository() error = %v", err)
	}
	if updated.Name != name || updated.Location != repository.Location || updated.ManagedBy != managedBy {
		t.Fatalf("UpdateRepository() = %+v, want updated fields with unchanged location", updated)
	}
	if !updated.UpdatedAt.Equal(clock) {
		t.Fatalf("UpdatedAt = %v, want %v", updated.UpdatedAt, clock)
	}
	if !updated.CreatedAt.Equal(frozen) {
		t.Fatalf("CreatedAt = %v, want %v", updated.CreatedAt, frozen)
	}
	if string(updated.Password) == originalCiphertext {
		t.Fatal("password ciphertext was not re-sealed")
	}
	decrypted, err := s.key.DecryptWithContext(updated.Password, repositoryPasswordPurpose, updated.ID)
	if err != nil {
		t.Fatalf("DecryptWithContext() error = %v", err)
	}
	if string(decrypted) != "rotated-password" {
		t.Fatalf("Decrypt() = %q, want rotated-password", decrypted)
	}

	// Partial updates leave other fields alone.
	renamed := "after-rename"
	again, err := s.UpdateRepository(ctx, repository.ID, UpdateRepositoryParams{Name: &renamed})
	if err != nil {
		t.Fatalf("UpdateRepository(partial) error = %v", err)
	}
	if again.Location != repository.Location || again.ManagedBy != managedBy {
		t.Fatalf("partial update changed other fields: %+v", again)
	}

	createTestRepo(t, s, "conflict")
	colliding := "conflict"
	if _, err := s.UpdateRepository(ctx, repository.ID, UpdateRepositoryParams{Name: &colliding}); !errors.Is(err, ErrConflict) {
		t.Fatalf("UpdateRepository(duplicate name) error = %v, want ErrConflict", err)
	}
	if _, err := s.UpdateRepository(ctx, "missing", UpdateRepositoryParams{Name: &renamed}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateRepository(missing) error = %v, want ErrNotFound", err)
	}
}

func TestRepositoryLocalLocationImmutable(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()

	local := createTestRepo(t, s, "locked-local")
	originalCiphertext := string(local.Password)

	moved := "/srv/restic/moved-local"
	if _, err := s.UpdateRepository(ctx, local.ID, UpdateRepositoryParams{Location: &moved}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdateRepository(local move) error = %v, want ErrInvalid", err)
	}
	stored, err := s.GetRepository(ctx, local.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Location != local.Location || stored.Name != local.Name || string(stored.Password) != originalCiphertext {
		t.Fatalf("rejected local move mutated repository: %+v", stored)
	}

	// A rejected update must be atomic even when other fields are also supplied.
	renamed := "renamed-local"
	if _, err := s.UpdateRepository(ctx, local.ID, UpdateRepositoryParams{
		Name: &renamed, Location: &moved,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdateRepository(local move with rename) error = %v, want ErrInvalid", err)
	}
	stored, err = s.GetRepository(ctx, local.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Name != local.Name || stored.Location != local.Location {
		t.Fatalf("rejected local move partially applied: %+v", stored)
	}

	// Same normalized location is allowed and remains a stored no-op.
	sameNormalized := "/srv/restic//locked-local/"
	noop, err := s.UpdateRepository(ctx, local.ID, UpdateRepositoryParams{Location: &sameNormalized})
	if err != nil {
		t.Fatalf("UpdateRepository(same normalized local location) error = %v", err)
	}
	if noop.Location != local.Location {
		t.Fatalf("same normalized local location changed stored value: %q -> %q", local.Location, noop.Location)
	}

	// REST repository locations remain mutable.
	rest, err := s.CreateRepository(ctx, CreateRepositoryParams{
		Name: "move-rest", Type: RepoTypeREST, Location: "rest:https://restic.example.com/one",
		Origin: RepoOriginAttach, Password: []byte("pw"),
	})
	if err != nil {
		t.Fatal(err)
	}
	restLocation := "rest:https://restic.example.com/two"
	movedRest, err := s.UpdateRepository(ctx, rest.ID, UpdateRepositoryParams{Location: &restLocation})
	if err != nil {
		t.Fatalf("UpdateRepository(rest move) error = %v", err)
	}
	if movedRest.Location != restLocation {
		t.Fatalf("REST location = %q, want %q", movedRest.Location, restLocation)
	}
}

func TestRepositoryDeleteCascades(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()

	repository := createTestRepo(t, s, "cascade")
	backup := createTestBackup(t, s, repository, "cascade-backup")
	token, _, err := s.CreateRepoToken(ctx, repository.ID, "agent", true)
	if err != nil {
		t.Fatalf("CreateRepoToken() error = %v", err)
	}
	run, err := s.CreateRun(ctx, CreateRunParams{RepoID: repository.ID, Operation: "backup", BackupID: &backup.ID})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}

	if err := s.DeleteRepository(ctx, repository.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("DeleteRepository(referenced) error = %v, want ErrConflict", err)
	} else if !strings.Contains(err.Error(), "cascade-backup") {
		t.Fatalf("DeleteRepository(referenced) error = %v, want backup name", err)
	}
	if err := s.DeleteBackup(ctx, backup.ID); err != nil {
		t.Fatalf("DeleteBackup() error = %v", err)
	}
	if err := s.DeleteRepository(ctx, repository.ID); err != nil {
		t.Fatalf("DeleteRepository() error = %v", err)
	}
	if err := s.DeleteRepository(ctx, repository.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteRepository(second) error = %v, want ErrNotFound", err)
	}
	if _, err := s.GetRepository(ctx, repository.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetRepository() error = %v, want ErrNotFound", err)
	}
	if _, err := s.GetRepoToken(ctx, token.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetRepoToken() after cascade error = %v, want ErrNotFound", err)
	}
	if _, err := s.GetBackup(ctx, backup.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetBackup() after cascade error = %v, want ErrNotFound", err)
	}
	if _, err := s.GetRun(ctx, run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetRun() after cascade error = %v, want ErrNotFound", err)
	}
}

func TestRepositoryErrorsDoNotLeakPassword(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	const plaintext = "leaky-password-value"
	params := CreateRepositoryParams{
		Name:     "leak-check",
		Type:     RepoTypeLocal,
		Location: "/srv/restic/leak-check",
		Origin:   RepoOriginInit,
		Password: []byte(plaintext),
	}
	if _, err := s.CreateRepository(ctx, params); err != nil {
		t.Fatalf("CreateRepository() error = %v", err)
	}
	_, err := s.CreateRepository(ctx, params) // duplicate name
	if err == nil {
		t.Fatal("CreateRepository(duplicate) error = nil, want error")
	}
	if strings.Contains(err.Error(), plaintext) {
		t.Fatalf("error message leaks the password: %q", err)
	}
}

func TestDecryptRepositoryPassword(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	const plaintext = "sealed-password-plaintext"
	repository, err := s.CreateRepository(ctx, CreateRepositoryParams{
		Name:     "decrypt",
		Type:     RepoTypeLocal,
		Location: "/srv/restic/decrypt",
		Origin:   RepoOriginAttach,
		Password: []byte(plaintext),
	})
	if err != nil {
		t.Fatalf("CreateRepository() error = %v", err)
	}

	got, err := s.DecryptRepositoryPassword(repository)
	if err != nil {
		t.Fatalf("DecryptRepositoryPassword() error = %v", err)
	}
	if string(got) != plaintext {
		t.Fatalf("DecryptRepositoryPassword() = %q, want the plaintext", got)
	}

	if _, err := s.DecryptRepositoryPassword(nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("DecryptRepositoryPassword(nil) error = %v, want ErrInvalid", err)
	}
	if _, err := s.DecryptRepositoryPassword(&Repository{Name: "empty"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("DecryptRepositoryPassword(empty) error = %v, want ErrInvalid", err)
	}

	// A Store without a key cannot open the ciphertext and must say so.
	keyless, err := Open(context.Background(), testDBPath(t))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer keyless.Close()
	if _, err := keyless.DecryptRepositoryPassword(repository); !errors.Is(err, ErrNoSecretKey) {
		t.Fatalf("DecryptRepositoryPassword() without key error = %v, want ErrNoSecretKey", err)
	}

	// Corrupted ciphertext must fail authentication without echoing anything.
	corrupted := *repository
	corrupted.Password = append(secret.Ciphertext(nil), repository.Password...)
	corrupted.Password[len(corrupted.Password)-1] ^= 0xff
	if _, err := s.DecryptRepositoryPassword(&corrupted); err == nil {
		t.Fatal("DecryptRepositoryPassword(corrupted) error = nil, want error")
	} else if strings.Contains(err.Error(), plaintext) {
		t.Fatalf("error leaks the password: %q", err)
	}
}
