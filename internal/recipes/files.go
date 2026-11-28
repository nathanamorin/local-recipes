package recipes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// MaxFileBytes caps uploaded and fetched files.
const MaxFileBytes = 10 << 20

// AllowedImageTypes are the content types accepted, detected from the
// file's bytes (never trusted from a filename or header). SVG is
// deliberately excluded: it can carry script.
var AllowedImageTypes = map[string]string{
	"image/jpeg": ".jpg",
	"image/png":  ".png",
	"image/gif":  ".gif",
	"image/webp": ".webp",
}

var (
	ErrFileTooLarge     = fmt.Errorf("file is larger than %d MB", MaxFileBytes>>20)
	ErrUnsupportedImage = errors.New("unsupported file type: upload a JPEG, PNG, GIF or WebP image")
	ErrInvalidImage     = errors.New("image_file_id must be a file uploaded to this recipe")
)

// RecipeFile is an image attached to a recipe. Metadata lives in
// Postgres; the bytes live on the files volume (see FileStore), keyed by
// ID.
type RecipeFile struct {
	ID          string    `json:"id" gorm:"primaryKey"`
	UserID      string    `json:"-" gorm:"index:idx_recipe_files_user_recipe,priority:1"`
	RecipeID    string    `json:"recipe_id" gorm:"index:idx_recipe_files_user_recipe,priority:2"`
	Filename    string    `json:"filename"`
	ContentType string    `json:"content_type"`
	Size        int64     `json:"size"`
	SHA256      string    `json:"sha256" gorm:"index"`
	SourceURL   string    `json:"source_url,omitempty"`
	CreatedAt   time.Time `json:"created_at"`

	// URL is where the file is served (GET), computed - not stored.
	URL string `json:"url" gorm:"-"`
}

func fileURL(id string) string { return "/api/files/" + id }

func (f *RecipeFile) AfterFind(*gorm.DB) error {
	f.URL = fileURL(f.ID)
	return nil
}

// FileStore holds file bytes, keyed by file ID: an S3 bucket in
// production (S3Store, a Ceph RGW bucket), or a local directory for
// development and tests (DirStore).
type FileStore interface {
	Put(ctx context.Context, id, contentType string, data []byte) error
	Open(ctx context.Context, id string) (io.ReadSeekCloser, error)
	Remove(ctx context.Context, id string) error
}

var fileIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// objectKey shards keys by the first two characters of the ID and
// rejects anything that isn't a UUID (no path tricks).
func objectKey(id string) (string, error) {
	if !fileIDPattern.MatchString(id) {
		return "", fmt.Errorf("invalid file id")
	}
	return id[:2] + "/" + id, nil
}

// DirStore keeps files in a local directory.
type DirStore struct {
	Dir string
}

func (s *DirStore) path(id string) (string, error) {
	key, err := objectKey(id)
	if err != nil {
		return "", err
	}
	return filepath.Join(s.Dir, filepath.FromSlash(key)), nil
}

// Put writes atomically: temp file in the same directory, fsync, rename -
// a crash never leaves a partial file under the final name.
func (s *DirStore) Put(_ context.Context, id, _ string, data []byte) error {
	p, err := s.path(id)
	if err != nil {
		return err
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}

func (s *DirStore) Open(_ context.Context, id string) (io.ReadSeekCloser, error) {
	p, err := s.path(id)
	if err != nil {
		return nil, err
	}
	return os.Open(p)
}

func (s *DirStore) Remove(_ context.Context, id string) error {
	p, err := s.path(id)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// URLFetcher downloads a URL (see internal/safefetch).
type URLFetcher interface {
	Get(ctx context.Context, rawURL string) (body []byte, finalURL string, err error)
}

func ownsRecipe(db *gorm.DB, userID, recipeID string) error {
	var n int64
	if err := db.Model(&Recipe{}).Where("user_id = ? AND id = ?", userID, recipeID).Count(&n).Error; err != nil {
		return err
	}
	if n == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

var unsafeFilenameChars = regexp.MustCompile(`[^A-Za-z0-9._ -]+`)

func cleanFilename(name, ext string) string {
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.TrimSuffix(name, path.Ext(name))
	name = strings.TrimSpace(unsafeFilenameChars.ReplaceAllString(name, ""))
	if name == "" || name == "." {
		name = "image"
	}
	if len(name) > 80 {
		name = name[:80]
	}
	return name + ext
}

// AddRecipeFile stores data as an image on userID's recipe. The type is
// sniffed from the bytes. Adding identical bytes to the same recipe again
// returns the existing file instead of a duplicate.
func AddRecipeFile(ctx context.Context, db *gorm.DB, store FileStore, userID, recipeID, filename string, data []byte, sourceURL string) (*RecipeFile, error) {
	if err := ownsRecipe(db, userID, recipeID); err != nil {
		return nil, err
	}
	if len(data) > MaxFileBytes {
		return nil, ErrFileTooLarge
	}
	if len(data) == 0 {
		return nil, ErrUnsupportedImage
	}
	contentType := http.DetectContentType(data)
	ext, ok := AllowedImageTypes[contentType]
	if !ok {
		return nil, ErrUnsupportedImage
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])

	var existing RecipeFile
	err := db.Where("user_id = ? AND recipe_id = ? AND sha256 = ?", userID, recipeID, digest).First(&existing).Error
	if err == nil {
		return &existing, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	f := RecipeFile{
		ID: uuid.NewString(), UserID: userID, RecipeID: recipeID,
		Filename: cleanFilename(filename, ext), ContentType: contentType,
		Size: int64(len(data)), SHA256: digest, SourceURL: sourceURL, CreatedAt: time.Now(),
	}
	if err := store.Put(ctx, f.ID, contentType, data); err != nil {
		return nil, fmt.Errorf("saving file: %w", err)
	}
	if err := db.Create(&f).Error; err != nil {
		store.Remove(ctx, f.ID)
		return nil, err
	}
	f.URL = fileURL(f.ID)
	return &f, nil
}

// AddRecipeFileFromURL downloads rawURL (via an SSRF-safe fetcher) and
// stores it like an upload.
func AddRecipeFileFromURL(ctx context.Context, db *gorm.DB, store FileStore, fetcher URLFetcher, userID, recipeID, rawURL string) (*RecipeFile, error) {
	if err := ownsRecipe(db, userID, recipeID); err != nil {
		return nil, err
	}
	data, finalURL, err := fetcher.Get(ctx, rawURL)
	if err != nil {
		return nil, fmt.Errorf("fetching %s: %w", rawURL, err)
	}
	name := "image"
	if u, err := url.Parse(finalURL); err == nil && path.Base(u.Path) != "/" && path.Base(u.Path) != "." {
		name = path.Base(u.Path)
	}
	return AddRecipeFile(ctx, db, store, userID, recipeID, name, data, rawURL)
}

// ListRecipeFiles lists a recipe's files, oldest first.
func ListRecipeFiles(db *gorm.DB, userID, recipeID string) ([]RecipeFile, error) {
	if err := ownsRecipe(db, userID, recipeID); err != nil {
		return nil, err
	}
	var files []RecipeFile
	err := db.Where("user_id = ? AND recipe_id = ?", userID, recipeID).Order("created_at asc").Find(&files).Error
	return files, err
}

// GetRecipeFile returns one of userID's files.
func GetRecipeFile(db *gorm.DB, userID, fileID string) (*RecipeFile, error) {
	var f RecipeFile
	if err := db.Where("user_id = ? AND id = ?", userID, fileID).First(&f).Error; err != nil {
		return nil, err
	}
	return &f, nil
}

// DeleteRecipeFile removes a file; if it was its recipe's cover image,
// the recipe is left without one.
func DeleteRecipeFile(ctx context.Context, db *gorm.DB, store FileStore, userID, fileID string) error {
	err := db.Transaction(func(tx *gorm.DB) error {
		res := tx.Where("user_id = ? AND id = ?", userID, fileID).Delete(&RecipeFile{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return tx.Model(&Recipe{}).Where("user_id = ? AND image_file_id = ?", userID, fileID).
			UpdateColumn("image_file_id", nil).Error
	})
	if err != nil {
		return err
	}
	// Metadata is gone, so the file is unreachable either way; a failed
	// object delete only leaves an orphan, which is logged by the caller.
	return store.Remove(ctx, fileID)
}

// SetRecipeImage sets (or, with an empty fileID, clears) a recipe's cover
// image. The file must belong to that recipe.
func SetRecipeImage(db *gorm.DB, userID, recipeID, fileID string) (*Recipe, error) {
	if err := ownsRecipe(db, userID, recipeID); err != nil {
		return nil, err
	}
	var value interface{}
	if fileID != "" {
		if err := validateRecipeImage(db, userID, recipeID, fileID); err != nil {
			return nil, err
		}
		value = fileID
	}
	if err := db.Model(&Recipe{}).Where("user_id = ? AND id = ?", userID, recipeID).
		UpdateColumn("image_file_id", value).Error; err != nil {
		return nil, err
	}
	return GetRecipe(db, userID, recipeID)
}

func validateRecipeImage(db *gorm.DB, userID, recipeID, fileID string) error {
	var n int64
	if err := db.Model(&RecipeFile{}).Where("user_id = ? AND recipe_id = ? AND id = ?", userID, recipeID, fileID).Count(&n).Error; err != nil {
		return err
	}
	if n == 0 {
		return ErrInvalidImage
	}
	return nil
}

// PurgeRecipe permanently deletes a recipe (see DeleteRecipe) and its
// files from the volume.
func PurgeRecipe(ctx context.Context, db *gorm.DB, store FileStore, userID, recipeID string) error {
	var ids []string
	if err := db.Model(&RecipeFile{}).Where("user_id = ? AND recipe_id = ?", userID, recipeID).Pluck("id", &ids).Error; err != nil {
		return err
	}
	if err := DeleteRecipe(db, userID, recipeID); err != nil {
		return err
	}
	var firstErr error
	for _, id := range ids {
		if err := store.Remove(ctx, id); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// LegacyImageMigration reports MigrateLegacyImages' work.
type LegacyImageMigration struct {
	Migrated int
	Failed   map[string]string // recipe ID -> error
}

// MigrateLegacyImages moves recipes' old external image URLs into the
// file store: each is downloaded, attached to its recipe and set as the
// cover, and the external URL is cleared. Idempotent - recipes that
// fail keep their legacy URL and are retried on the next run.
func MigrateLegacyImages(ctx context.Context, db *gorm.DB, store FileStore, fetcher URLFetcher) (LegacyImageMigration, error) {
	result := LegacyImageMigration{Failed: map[string]string{}}
	var pending []Recipe
	if err := db.Where("image_url <> '' AND image_url IS NOT NULL AND image_file_id IS NULL").Find(&pending).Error; err != nil {
		return result, err
	}
	for _, r := range pending {
		f, err := AddRecipeFileFromURL(ctx, db, store, fetcher, r.UserID, r.ID, r.LegacyImageURL)
		if err == nil {
			err = db.Model(&Recipe{}).Where("id = ?", r.ID).
				UpdateColumns(map[string]interface{}{"image_file_id": f.ID, "image_url": ""}).Error
		}
		if err != nil {
			result.Failed[r.ID] = err.Error()
			continue
		}
		result.Migrated++
	}
	return result, nil
}
