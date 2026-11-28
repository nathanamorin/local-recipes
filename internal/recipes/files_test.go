package recipes

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"gorm.io/gorm"
)

func pngBytes(t *testing.T, c color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for x := 0; x < 4; x++ {
		for y := 0; y < 4; y++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type fakeFetcher map[string][]byte

func (f fakeFetcher) Get(_ context.Context, u string) ([]byte, string, error) {
	if b, ok := f[u]; ok {
		return b, u, nil
	}
	return nil, "", errors.New("404")
}

func fileExists(store *DirStore, id string) bool {
	p, err := store.path(id)
	if err != nil {
		return false
	}
	_, err = os.Stat(p)
	return err == nil
}

func TestRecipeFiles(t *testing.T) {
	db := newTestDB(t)
	store := &DirStore{Dir: t.TempDir()}
	const user = "alice"
	r, _ := CreateRecipe(db, user, RecipeInput{Title: "Pretzels", BodyMarkdown: "x"})
	other, _ := CreateRecipe(db, user, RecipeInput{Title: "Soup", BodyMarkdown: "x"})
	red := pngBytes(t, color.RGBA{255, 0, 0, 255})

	// Upload: type sniffed from bytes, filename sanitized, bytes on disk.
	f, err := AddRecipeFile(context.Background(), db, store, user, r.ID, "../../evil name?.txt", red, "")
	if err != nil {
		t.Fatal(err)
	}
	if f.ContentType != "image/png" || f.Filename != "evil name.png" || f.Size != int64(len(red)) || f.URL != "/api/files/"+f.ID {
		t.Fatalf("unexpected file: %+v", f)
	}
	if p, _ := store.path(f.ID); filepath.Dir(filepath.Dir(p)) != store.Dir || !fileExists(store, f.ID) {
		t.Fatalf("file not stored under the sharded dir: %s", p)
	}
	// Same bytes on the same recipe dedupe; on another recipe they don't.
	if again, _ := AddRecipeFile(context.Background(), db, store, user, r.ID, "copy.png", red, ""); again.ID != f.ID {
		t.Fatal("identical upload should return the existing file")
	}
	onOther, _ := AddRecipeFile(context.Background(), db, store, user, other.ID, "copy.png", red, "")
	if onOther.ID == f.ID {
		t.Fatal("files must be per recipe")
	}

	// Rejections.
	for name, data := range map[string][]byte{
		"svg":   []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`),
		"text":  []byte("hello"),
		"empty": {},
	} {
		if _, err := AddRecipeFile(context.Background(), db, store, user, r.ID, name, data, ""); !errors.Is(err, ErrUnsupportedImage) {
			t.Errorf("%s: got %v, want ErrUnsupportedImage", name, err)
		}
	}
	if _, err := AddRecipeFile(context.Background(), db, store, user, r.ID, "big.png", append(red, make([]byte, MaxFileBytes)...), ""); !errors.Is(err, ErrFileTooLarge) {
		t.Errorf("oversize: got %v", err)
	}
	if _, err := AddRecipeFile(context.Background(), db, store, "mallory", r.ID, "x.png", red, ""); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("another user's recipe: got %v", err)
	}
	if _, err := GetRecipeFile(db, "mallory", f.ID); err == nil {
		t.Error("another user read the file")
	}

	// Cover image: must be one of this recipe's files.
	if _, err := SetRecipeImage(db, user, r.ID, onOther.ID); !errors.Is(err, ErrInvalidImage) {
		t.Errorf("cover from another recipe: got %v", err)
	}
	withCover, err := SetRecipeImage(db, user, r.ID, f.ID)
	if err != nil || withCover.ImageURL != "/api/files/"+f.ID {
		t.Fatalf("set cover: %+v %v", withCover, err)
	}
	// UpdateRecipe with nil keeps it; "" clears it.
	if up, _ := UpdateRecipe(db, user, r.ID, RecipeInput{Title: "Pretzels!", BodyMarkdown: "x"}); up.ImageFileID == nil {
		t.Fatal("nil ImageFileID should keep the cover")
	}
	empty := ""
	if up, _ := UpdateRecipe(db, user, r.ID, RecipeInput{Title: "Pretzels", BodyMarkdown: "x", ImageFileID: &empty}); up.ImageFileID != nil || up.ImageURL != "" {
		t.Fatal(`"" ImageFileID should clear the cover`)
	}
	if _, err := CreateRecipe(db, user, RecipeInput{Title: "New", BodyMarkdown: "x", ImageFileID: &f.ID}); !errors.Is(err, ErrInvalidImage) {
		t.Errorf("create with a file id: got %v", err)
	}

	// Deleting the cover file clears the cover and removes the bytes.
	SetRecipeImage(db, user, r.ID, f.ID)
	if err := DeleteRecipeFile(context.Background(), db, store, user, f.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := GetRecipe(db, user, r.ID); got.ImageFileID != nil || fileExists(store, f.ID) {
		t.Fatalf("delete left cover/bytes behind: %+v", got)
	}

	// From URL (fake fetcher; the real one is covered in safefetch).
	blue := pngBytes(t, color.RGBA{0, 0, 255, 255})
	fetcher := fakeFetcher{"https://img.example.com/dish.png": blue}
	fu, err := AddRecipeFileFromURL(context.Background(), db, store, fetcher, user, r.ID, "https://img.example.com/dish.png")
	if err != nil || fu.Filename != "dish.png" || fu.SourceURL != "https://img.example.com/dish.png" {
		t.Fatalf("from URL: %+v %v", fu, err)
	}

	// Purging a recipe removes its files from disk too.
	if err := PurgeRecipe(context.Background(), db, store, user, r.ID); err != nil {
		t.Fatal(err)
	}
	if fileExists(store, fu.ID) {
		t.Fatal("purged recipe's file still on disk")
	}
	var n int64
	db.Model(&RecipeFile{}).Where("recipe_id = ?", r.ID).Count(&n)
	if n != 0 {
		t.Fatalf("%d file rows left after purge", n)
	}
	if list, _ := ListRecipeFiles(db, user, other.ID); len(list) != 1 {
		t.Fatalf("other recipe's files affected: %d", len(list))
	}
}

func TestMigrateLegacyImages(t *testing.T) {
	db := newTestDB(t)
	store := &DirStore{Dir: t.TempDir()}
	good, _ := CreateRecipe(db, "alice", RecipeInput{Title: "Good", BodyMarkdown: "x"})
	bad, _ := CreateRecipe(db, "bob", RecipeInput{Title: "Bad", BodyMarkdown: "x"})
	none, _ := CreateRecipe(db, "alice", RecipeInput{Title: "None", BodyMarkdown: "x"})
	db.Model(&Recipe{}).Where("id = ?", good.ID).Update("image_url", "https://img.example.com/good.png")
	db.Model(&Recipe{}).Where("id = ?", bad.ID).Update("image_url", "https://img.example.com/missing.png")

	fetcher := fakeFetcher{"https://img.example.com/good.png": pngBytes(t, color.White)}
	res, err := MigrateLegacyImages(context.Background(), db, store, fetcher)
	if err != nil || res.Migrated != 1 || len(res.Failed) != 1 || res.Failed[bad.ID] == "" {
		t.Fatalf("migration result %+v %v", res, err)
	}
	g, _ := GetRecipe(db, "alice", good.ID)
	if g.ImageFileID == nil || g.LegacyImageURL != "" || !fileExists(store, *g.ImageFileID) {
		t.Fatalf("good recipe not migrated: %+v", g)
	}
	files, _ := ListRecipeFiles(db, "alice", good.ID)
	if len(files) != 1 || files[0].SourceURL != "https://img.example.com/good.png" {
		t.Fatalf("migrated file: %+v", files)
	}
	b, _ := GetRecipe(db, "bob", bad.ID)
	if b.ImageFileID != nil || b.LegacyImageURL == "" {
		t.Fatal("failed migration should keep the legacy URL for a retry")
	}
	if n, _ := GetRecipe(db, "alice", none.ID); n.ImageFileID != nil {
		t.Fatal("recipe without an image was touched")
	}

	// Idempotent: rerunning only retries the failure.
	fetcher["https://img.example.com/missing.png"] = pngBytes(t, color.Black)
	res, _ = MigrateLegacyImages(context.Background(), db, store, fetcher)
	if res.Migrated != 1 || len(res.Failed) != 0 {
		t.Fatalf("rerun: %+v", res)
	}
	if files, _ := ListRecipeFiles(db, "alice", good.ID); len(files) != 1 {
		t.Fatal("rerun duplicated an already migrated image")
	}
}
