package httpserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/andrei-soimu/KumoKeep/server/internal/photos"
	"github.com/andrei-soimu/KumoKeep/server/internal/photos/phototest"
)

type timelineDTO struct {
	Photos     []photoDTO `json:"photos"`
	Next       *string    `json:"next"`
	Processing int        `json:"processing"`
}

func (e *testEnv) timeline(t *testing.T, query string) timelineDTO {
	t.Helper()
	r := e.do(t, "GET", "/api/v1/photos"+query, "", nil)
	if r.StatusCode != 200 {
		t.Fatalf("timeline %s: %d %+v", query, r.StatusCode, decodeError(t, r))
	}
	return decodeJSONBody[timelineDTO](t, r)
}

// process runs the queued photo jobs, as the workers would.
func (e *testEnv) process(t *testing.T) {
	t.Helper()
	if err := e.jobs.RunDue(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func uploadID(t *testing.T, r *http.Response) string {
	t.Helper()
	if r.StatusCode != http.StatusNoContent {
		t.Fatalf("upload: %d", r.StatusCode)
	}
	return r.Header.Get("Kumokeep-Node-Id")
}

func TestPhotosFlow(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")

	if tl := e.timeline(t, ""); len(tl.Photos) != 0 || tl.Next != nil {
		t.Fatalf("empty: %+v", tl)
	}

	// Uploads go to /Photos/<year>/<month>.
	r := e.do(t, "POST", "/api/v1/photos/upload-folder", "", nil)
	folder := decodeJSONBody[nodeDTO](t, r)
	if r.StatusCode != 200 || !strings.HasPrefix(folder.Path, "/Photos/20") {
		t.Fatalf("upload folder: %d %+v", r.StatusCode, folder)
	}
	trip := string(phototest.JPEG(64, 32, phototest.EXIF{
		Make: "Canon", Model: "Canon EOS R6", Taken: "2021:07:14 18:30:05", Orientation: 6,
		LatRef: "N", Lat: [3]uint32{45, 30, 0}, LonRef: "E", Lon: [3]uint32{9, 15, 0},
	}))
	tripID := uploadID(t, e.tusUpload(t, folder.ID, "IMG_0001.JPG", trip, 1<<20))
	plainID := uploadID(t, e.tusUpload(t, folder.ID, "screenshot.jpg", string(phototest.JPEG(40, 30, phototest.EXIF{})), 1<<20))
	uploadID(t, e.tusUpload(t, folder.ID, "readme.txt", "not a photo", 100))
	brokenID := uploadID(t, e.tusUpload(t, folder.ID, "broken.jpg", "\xff\xd8 not really", 100))

	tl := e.timeline(t, "")
	if len(tl.Photos) != 3 || tl.Processing != 3 || tl.Photos[0].State != "pending" {
		t.Fatalf("before processing: %+v", tl)
	}
	e.process(t)
	tl = e.timeline(t, "")
	if len(tl.Photos) != 3 || tl.Processing != 0 {
		t.Fatalf("after processing: %+v", tl)
	}
	byID := map[string]photoDTO{}
	for _, p := range tl.Photos {
		byID[p.ID] = p
	}
	p := byID[tripID]
	if p.State != "ready" || p.TakenAt != "2021-07-14T18:30:05" || p.Camera != "Canon EOS R6" ||
		p.Width != 32 || p.Height != 64 || p.Latitude == nil || *p.Latitude != 45.5 || p.ThumbVersion != 1 || p.Kind != "image" {
		t.Fatalf("trip photo: %+v", p)
	}
	if s := byID[plainID]; !strings.HasSuffix(s.TakenAt, "Z") { // the file time: an instant
		t.Fatalf("plain photo's date: %+v", s)
	}
	if b := byID[brokenID]; b.State != "failed" || b.ThumbVersion != 0 {
		t.Fatalf("broken: %+v", b)
	}
	// Newest first: the photo without EXIF is dated by its file time (now).
	if tl.Photos[len(tl.Photos)-1].ID != tripID {
		t.Fatalf("order: %+v", tl.Photos)
	}

	// Thumbnails: WebP with vipsthumbnail, else JPEG from the Go fallback.
	r = e.do(t, "GET", "/api/v1/photos/"+tripID+"/thumbnail?size=s&v=1", "", nil)
	body, _ := io.ReadAll(r.Body)
	wantType := "image/jpeg"
	if photos.FindTools().Vips != "" {
		wantType = "image/webp"
	}
	if r.StatusCode != 200 || r.Header.Get("Content-Type") != wantType || len(body) == 0 ||
		!strings.Contains(r.Header.Get("Cache-Control"), "immutable") || !strings.Contains(r.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("thumbnail: %d %v", r.StatusCode, r.Header)
	}
	if r := e.do(t, "GET", "/api/v1/photos/"+tripID+"/thumbnail?size=l", "", nil); r.StatusCode != 200 || r.Header.Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("thumbnail without v: %d %v", r.StatusCode, r.Header)
	}
	if r := e.do(t, "GET", "/api/v1/photos/"+brokenID+"/thumbnail", "", nil); decodeError(t, r).Error != "thumbnail_pending" {
		t.Fatalf("broken thumbnail: %d", r.StatusCode)
	}

	// Pages.
	first := e.timeline(t, "?limit=2")
	if len(first.Photos) != 2 || first.Next == nil {
		t.Fatalf("page 1: %+v", first)
	}
	second := e.timeline(t, "?limit=2&cursor="+*first.Next)
	if len(second.Photos) != 1 || second.Next != nil || second.Photos[0].ID != tripID {
		t.Fatalf("page 2: %+v", second)
	}
	if r := e.do(t, "GET", "/api/v1/photos?cursor=nonsense", "", nil); decodeError(t, r).Error != "invalid_cursor" {
		t.Fatalf("bad cursor: %d", r.StatusCode)
	}

	// Albums point at files.
	r = e.do(t, "POST", "/api/v1/albums", `{"name":"  Summer 2021 "}`, nil)
	album := decodeJSONBody[albumDTO](t, r)
	if r.StatusCode != 201 || album.Name != "Summer 2021" || album.Count != 0 || album.CoverID != nil {
		t.Fatalf("create album: %d %+v", r.StatusCode, album)
	}
	if r := e.do(t, "POST", "/api/v1/albums", `{"name":""}`, nil); decodeError(t, r).Error != "invalid_album_name" {
		t.Fatalf("empty name: %d", r.StatusCode)
	}
	// In the order added, the first the cover; the trip photo was taken
	// before the screenshot, which has only its upload time.
	add := `{"ids":["` + tripID + `","` + plainID + `"]}`
	if a := decodeJSONBody[albumDTO](t, e.do(t, "POST", "/api/v1/albums/"+album.ID+"/photos", add, nil)); a.Count != 2 || a.CoverID == nil || *a.CoverID != tripID || a.Sort != "added" {
		t.Fatalf("add: %+v", a)
	}
	order := func(query string) []string {
		var ids []string
		for _, p := range e.timeline(t, "?album="+album.ID+query).Photos {
			ids = append(ids, p.ID)
		}
		return ids
	}
	// Adding again keeps the place; a page at a time follows the order.
	e.do(t, "POST", "/api/v1/albums/"+album.ID+"/photos", `{"ids":["`+tripID+`"]}`, nil)
	page1 := e.timeline(t, "?album="+album.ID+"&limit=1")
	if got := order(""); !slices.Equal(got, []string{tripID, plainID}) || page1.Next == nil || page1.Photos[0].ID != tripID {
		t.Fatalf("order added: %v, first page %+v", got, page1)
	}
	if got := order("&limit=1&cursor=" + *page1.Next); !slices.Equal(got, []string{plainID}) {
		t.Fatalf("second page: %v", got)
	}
	// By date taken: newest first, and the cover follows.
	if a := decodeJSONBody[albumDTO](t, e.do(t, "PATCH", "/api/v1/albums/"+album.ID, `{"sort":"taken"}`, nil)); a.Sort != "taken" || *a.CoverID != plainID {
		t.Fatalf("sort by taken: %+v", a)
	}
	if got := order(""); !slices.Equal(got, []string{plainID, tripID}) {
		t.Fatalf("order taken: %v", got)
	}
	if r := e.do(t, "PATCH", "/api/v1/albums/"+album.ID, `{"sort":"name"}`, nil); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad sort: %d", r.StatusCode)
	}
	e.do(t, "PATCH", "/api/v1/albums/"+album.ID, `{"sort":"added"}`, nil)
	if r := e.do(t, "POST", "/api/v1/albums/"+album.ID+"/photos", `{"ids":["`+folder.ID+`"]}`, nil); decodeError(t, r).Error != "not_a_photo" {
		t.Fatalf("add a folder: %d", r.StatusCode)
	}
	if a := decodeJSONBody[albumDTO](t, e.do(t, "PATCH", "/api/v1/albums/"+album.ID, `{"name":"Lake","cover_id":"`+tripID+`"}`, nil)); a.Name != "Lake" || *a.CoverID != tripID {
		t.Fatalf("update: %+v", a)
	}
	if got := e.timeline(t, "?album="+album.ID); len(got.Photos) != 2 {
		t.Fatalf("album photos: %+v", got)
	}
	got := decodeJSONBody[photoDTO](t, e.do(t, "GET", "/api/v1/photos/"+tripID, "", nil))
	if len(got.Albums) != 1 || got.Albums[0] != album.ID {
		t.Fatalf("photo's albums: %+v", got)
	}

	// Moving a photo out of /Photos takes it out of the timeline and album
	// counts; moving it back brings it back, in its albums.
	root := e.rootID(t)
	if r := e.do(t, "PATCH", "/api/v1/files/"+plainID, `{"parent_id":"`+root+`"}`, nil); r.StatusCode != 200 {
		t.Fatalf("move out: %d", r.StatusCode)
	}
	if got := e.timeline(t, "?album="+album.ID); len(got.Photos) != 1 {
		t.Fatalf("album after move out: %+v", got)
	}
	if r := e.do(t, "PATCH", "/api/v1/files/"+plainID, `{"parent_id":"`+folder.ID+`"}`, nil); r.StatusCode != 200 {
		t.Fatalf("move back: %d", r.StatusCode)
	}
	if got := e.timeline(t, "?album="+album.ID); len(got.Photos) != 2 {
		t.Fatalf("album after move back: %+v", got)
	}
	if r := e.do(t, "POST", "/api/v1/albums/"+album.ID+"/photos/remove", `{"ids":["`+plainID+`"]}`, nil); decodeJSONBody[albumDTO](t, r).Count != 1 {
		t.Fatalf("remove from album")
	}
	// Photos in no album: the two not in "Lake".
	if got := e.timeline(t, "?no_album=true"); len(got.Photos) != 2 || slices.ContainsFunc(got.Photos, func(p photoDTO) bool { return p.ID == tripID }) {
		t.Fatalf("no album: %+v", got)
	}
	if r := e.do(t, "GET", "/api/v1/photos?no_album=true&album="+album.ID, "", nil); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("album and no_album: %d", r.StatusCode)
	}

	// Trashing the file drops it and its thumbnails.
	if r := e.do(t, "DELETE", "/api/v1/files/"+tripID, "", nil); r.StatusCode != 204 {
		t.Fatalf("trash: %d", r.StatusCode)
	}
	if r := e.do(t, "GET", "/api/v1/photos/"+tripID, "", nil); decodeError(t, r).Error != "not_a_photo" {
		t.Fatalf("trashed photo: %d", r.StatusCode)
	}

	// Bob sees none of it.
	e.do(t, "POST", "/api/v1/auth/logout", "", nil)
	e.loginAs(t, "bob")
	for _, path := range []string{"/api/v1/photos/" + plainID, "/api/v1/photos/" + plainID + "/thumbnail", "/api/v1/albums/" + album.ID} {
		if r := e.do(t, "GET", path, "", nil); r.StatusCode != http.StatusNotFound {
			t.Errorf("bob %s: %d", path, r.StatusCode)
		}
	}
	if r := e.do(t, "DELETE", "/api/v1/albums/"+album.ID, "", nil); r.StatusCode != http.StatusNotFound {
		t.Errorf("bob deletes alice's album: %d", r.StatusCode)
	}
	if len(e.timeline(t, "").Photos) != 0 {
		t.Error("bob's timeline isn't empty")
	}
}

func TestPhotoVideo(t *testing.T) {
	tools := photos.FindTools()
	if tools.FFmpeg == "" || tools.FFprobe == "" {
		t.Skip("ffmpeg isn't installed")
	}
	clip := filepath.Join(t.TempDir(), "clip.mp4")
	if out, err := exec.Command(tools.FFmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc=size=320x240:rate=10:duration=2",
		"-pix_fmt", "yuv420p", clip).CombinedOutput(); err != nil {
		t.Skipf("can't make a test video: %v %s", err, out)
	}
	data, _ := os.ReadFile(clip)
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	folder := decodeJSONBody[nodeDTO](t, e.do(t, "POST", "/api/v1/photos/upload-folder", "", nil))
	id := uploadID(t, e.tusUpload(t, folder.ID, "clip.mp4", string(data), 1<<20))
	e.timeline(t, "")
	e.process(t)
	p := decodeJSONBody[photoDTO](t, e.do(t, "GET", "/api/v1/photos/"+id, "", nil))
	if p.Kind != "video" || p.State != "ready" || p.Width != 320 || p.Height != 240 || p.DurationMs < 1900 {
		t.Fatalf("video: %+v", p)
	}
	if r := e.do(t, "GET", "/api/v1/photos/"+id+"/thumbnail?size=l", "", nil); r.StatusCode != 200 {
		t.Fatalf("poster: %d", r.StatusCode)
	}
}

// The mobile app's backup: which photos the server has already, and the
// folder for the month a photo was taken.
func TestPhotoBackupHelpers(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")

	r := e.do(t, "POST", "/api/v1/photos/upload-folder?month=2019-03", "", nil)
	folder := decodeJSONBody[nodeDTO](t, r)
	if r.StatusCode != 200 || folder.Path != "/Photos/2019/03" {
		t.Fatalf("upload folder for March 2019: %d %+v", r.StatusCode, folder)
	}
	for _, bad := range []string{"2019-13", "March", "0000-01"} {
		if r := e.do(t, "POST", "/api/v1/photos/upload-folder?month="+bad, "", nil); r.StatusCode != 400 {
			t.Fatalf("month %q: %d", bad, r.StatusCode)
		}
	}

	kept, trashed, missing := "a kept photo", "a trashed photo", "never uploaded"
	uploadID(t, e.tusUpload(t, folder.ID, "kept.jpg", kept, 100))
	trashedID := uploadID(t, e.tusUpload(t, folder.ID, "trashed.jpg", trashed, 100))
	if r := e.do(t, "DELETE", "/api/v1/files/"+trashedID, "", nil); r.StatusCode != 204 {
		t.Fatalf("trash: %d", r.StatusCode)
	}
	hash := func(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
	known := func(user string, hashes ...string) []string {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"sha256": hashes})
		r := e.do(t, "POST", "/api/v1/photos/known", string(b), nil)
		if r.StatusCode != 200 {
			t.Fatalf("known: %d %+v", r.StatusCode, decodeError(t, r))
		}
		out := decodeJSONBody[struct{ Known []string }](t, r).Known
		sort.Strings(out)
		return out
	}
	want := []string{hash(kept), hash(trashed)}
	sort.Strings(want)
	if got := known("alice", hash(kept), hash(trashed), hash(missing)); !slices.Equal(got, want) {
		t.Fatalf("known: %v, want %v", got, want)
	}
	if got := known("alice"); len(got) != 0 {
		t.Fatalf("no hashes: %v", got)
	}
	for _, body := range []string{`{"sha256":["zz"]}`, `{"sha256":["abcd"]}`,
		`{"sha256":[` + strings.TrimSuffix(strings.Repeat(`"`+hash(kept)+`",`, 501), ",") + `]}`} {
		if r := e.do(t, "POST", "/api/v1/photos/known", body, nil); r.StatusCode != 400 {
			t.Fatalf("%.40s: %d", body, r.StatusCode)
		}
	}

	// Someone else's files aren't known to alice.
	e.loginAs(t, "bob")
	if got := known("bob", hash(kept)); len(got) != 0 {
		t.Fatalf("bob knows alice's photo: %v", got)
	}
}
