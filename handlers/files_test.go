package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/labstack/echo/v4"
	"github.com/nathanamorin/local-recipes/internal/identity"
	"github.com/nathanamorin/local-recipes/internal/recipes"
	"gorm.io/gorm"
)

type stubFetcher struct{}

func (stubFetcher) Get(context.Context, string) ([]byte, string, error) {
	return nil, "", errors.New("address is not a public internet address")
}

func testPNG() []byte {
	var buf bytes.Buffer
	png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 3, 3)))
	return buf.Bytes()
}

func setupFiles(t *testing.T) (*echo.Echo, *recipes.DirStore, string) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := recipes.AutoMigrate(db); err != nil {
		t.Fatal(err)
	}
	store := &recipes.DirStore{Dir: t.TempDir()}
	e := echo.New()
	New(db, WithFiles(store, stubFetcher{})).Register(e)
	r, err := recipes.CreateRecipe(db, "alice", recipes.RecipeInput{Title: "Pretzels", BodyMarkdown: "x"})
	if err != nil {
		t.Fatal(err)
	}
	return e, store, r.ID
}

func do(e *echo.Echo, user, method, path string, body []byte, contentType string, hdr ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	if user != "" {
		req.Header.Set(identity.Header, user)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func multipartBody(t *testing.T, name string, data []byte) ([]byte, string) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fw, _ := w.CreateFormFile("file", name)
	fw.Write(data)
	w.Close()
	return buf.Bytes(), w.FormDataContentType()
}

func TestFileAPI(t *testing.T) {
	e, store, recipeID := setupFiles(t)
	base := APIPrefix + "/recipes/" + recipeID

	// Upload.
	body, ct := multipartBody(t, "dish.png", testPNG())
	rec := do(e, "alice", http.MethodPost, base+"/files", body, ct)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	var f recipes.RecipeFile
	json.Unmarshal(rec.Body.Bytes(), &f)
	if f.URL != APIPrefix+"/files/"+f.ID || f.ContentType != "image/png" {
		t.Fatalf("upload response: %+v", f)
	}
	if _, err := os.Stat(filepath.Join(store.Dir, f.ID[:2], f.ID)); err != nil {
		t.Fatalf("bytes not on disk: %v", err)
	}

	// Rejections.
	svg, ct := multipartBody(t, "x.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`))
	if rec := do(e, "alice", http.MethodPost, base+"/files", svg, ct); rec.Code != http.StatusBadRequest {
		t.Errorf("svg upload: %d", rec.Code)
	}
	huge, ct := multipartBody(t, "big.png", append(testPNG(), make([]byte, recipes.MaxFileBytes+(2<<20))...))
	if rec := do(e, "alice", http.MethodPost, base+"/files", huge, ct); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversize upload: %d %s", rec.Code, rec.Body)
	}
	mb, mct := multipartBody(t, "dish.png", testPNG())
	if rec := do(e, "mallory", http.MethodPost, base+"/files", mb, mct); rec.Code != http.StatusNotFound {
		t.Errorf("upload to another user's recipe: %d", rec.Code)
	}
	if rec := do(e, "alice", http.MethodPost, base+"/files/from-url", []byte(`{"url":"http://169.254.169.254/latest/meta-data"}`), "application/json"); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("blocked from-url: %d %s", rec.Code, rec.Body)
	}

	// Fetch: bytes + safe headers; 304 on matching ETag; other users 404.
	rec = do(e, "alice", http.MethodGet, f.URL, nil, "")
	h := rec.Header()
	if rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), testPNG()) || h.Get("Content-Type") != "image/png" ||
		h.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(h.Get("Content-Security-Policy"), "sandbox") ||
		!strings.HasPrefix(h.Get("Cache-Control"), "private") {
		t.Fatalf("GET file: %d headers=%v", rec.Code, h)
	}
	if rec := do(e, "alice", http.MethodGet, f.URL, nil, "", "If-None-Match", h.Get("ETag")); rec.Code != http.StatusNotModified {
		t.Errorf("conditional GET: %d", rec.Code)
	}
	if rec := do(e, "mallory", http.MethodGet, f.URL, nil, ""); rec.Code != http.StatusNotFound {
		t.Errorf("other user's file: %d", rec.Code)
	}

	// Cover via recipe update: image_url rejected, image_file_id accepted,
	// and echoing back the API's own image_url alongside it is fine.
	update := func(extra string) *httptest.ResponseRecorder {
		return do(e, "alice", http.MethodPut, base, []byte(`{"title":"Pretzels","body_markdown":"x"`+extra+`}`), "application/json")
	}
	if rec := update(`,"image_url":"https://evil.example/x.png"`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "image_url is no longer accepted") {
		t.Errorf("external image_url: %d %s", rec.Code, rec.Body)
	}
	if rec := update(`,"image_file_id":"` + f.ID + `","image_url":"/api/files/` + f.ID + `"`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"image_url":"/api/files/`+f.ID) {
		t.Errorf("set cover via update: %d %s", rec.Code, rec.Body)
	}
	if rec := update(`,"image_file_id":"not-a-file"`); rec.Code != http.StatusBadRequest {
		t.Errorf("bad image_file_id: %d", rec.Code)
	}

	// List, delete (cover cleared), permanent recipe delete removes bytes.
	rec = do(e, "alice", http.MethodGet, base+"/files", nil, "")
	if !strings.Contains(rec.Body.String(), f.ID) {
		t.Fatalf("list: %s", rec.Body)
	}
	body2, ct2 := multipartBody(t, "two.png", append(testPNG(), 1))
	var f2 recipes.RecipeFile
	json.Unmarshal(do(e, "alice", http.MethodPost, base+"/files", body2, ct2).Body.Bytes(), &f2)
	if rec := do(e, "alice", http.MethodDelete, f.URL, nil, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}
	if rec := do(e, "alice", http.MethodGet, base, nil, ""); strings.Contains(rec.Body.String(), `"image_file_id"`) {
		t.Error("deleting the cover should clear it")
	}
	if rec := do(e, "alice", http.MethodDelete, base, nil, ""); rec.Code != 200 {
		t.Fatalf("delete recipe: %d", rec.Code)
	}
	if _, err := os.Stat(filepath.Join(store.Dir, f2.ID[:2], f2.ID)); !os.IsNotExist(err) {
		t.Error("deleting a recipe should remove its files from disk")
	}
}
