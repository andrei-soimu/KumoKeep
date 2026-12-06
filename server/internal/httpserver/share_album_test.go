package httpserver

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/andrei-soimu/KumoKeep/server/internal/photos/phototest"
	"github.com/evanoberholster/imagemeta"
)

type publicAlbumPage struct {
	Photos []map[string]any `json:"photos"`
	Next   *string          `json:"next"`
}

func unzip(t *testing.T, r *http.Response) map[string][]byte {
	t.Helper()
	if r.StatusCode != 200 || r.Header.Get("Content-Type") != "application/zip" {
		t.Fatalf("zip: %d %v", r.StatusCode, r.Header)
	}
	b, _ := io.ReadAll(r.Body)
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name], _ = io.ReadAll(rc)
		rc.Close()
	}
	return out
}

func TestAlbumShare(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	folder := decodeJSONBody[nodeDTO](t, e.do(t, "POST", "/api/v1/photos/upload-folder", "", nil))
	other := e.mkdirAt(t, folder.ID, "other")
	rome := string(phototest.JPEG(32, 24, phototest.EXIF{Make: "Canon", Model: "R6", Taken: "2026:05:01 10:20:30",
		Lat: [3]uint32{41, 53, 24}, LatRef: "N", Lon: [3]uint32{12, 29, 32}, LonRef: "E"}))
	a := e.uploadAt(t, folder.ID, "rome.jpg", rome)
	b := e.uploadAt(t, other, "rome.jpg", string(phototest.JPEG(20, 20, phototest.EXIF{Taken: "2026:05:02 10:00:00"})))
	c := e.uploadAt(t, folder.ID, "private.jpg", string(phototest.JPEG(20, 20, phototest.EXIF{})))
	e.timeline(t, "") // indexes them
	e.process(t)

	album := decodeJSONBody[albumDTO](t, e.do(t, "POST", "/api/v1/albums", `{"name":"Rome"}`, nil))
	if r := e.do(t, "POST", "/api/v1/albums/"+album.ID+"/photos", `{"ids":["`+a+`","`+b+`"]}`, nil); r.StatusCode != 200 {
		t.Fatalf("add: %d", r.StatusCode)
	}

	r := e.do(t, "POST", "/api/v1/albums/"+album.ID+"/shares", `{}`, nil)
	sh := decodeJSONBody[shareDTO](t, r)
	if r.StatusCode != 201 || sh.Kind != "album" || sh.Name != "Rome" || sh.AlbumID == nil || *sh.AlbumID != album.ID || sh.NodeID != nil || !sh.Available {
		t.Fatalf("create: %d %+v", r.StatusCode, sh)
	}
	if r := e.do(t, "POST", "/api/v1/albums/nope/shares", `{}`, nil); r.StatusCode != 404 {
		t.Fatalf("no such album: %d", r.StatusCode)
	}
	list := decodeJSONBody[struct{ Shares []shareDTO }](t, e.do(t, "GET", "/api/v1/shares", "", nil))
	if len(list.Shares) != 1 || list.Shares[0].Name != "Rome" || list.Shares[0].Kind != "album" {
		t.Fatalf("list: %+v", list)
	}
	if l := decodeJSONBody[struct{ Shares []shareDTO }](t, e.do(t, "GET", "/api/v1/albums/"+album.ID+"/shares", "", nil)); len(l.Shares) != 1 {
		t.Fatalf("album list: %+v", l)
	}
	tok := tokenOf(sh)
	base := "/api/v1/public/shares/" + tok

	info := decodeJSONBody[map[string]any](t, e.public(t, "GET", base, "", nil))
	item, _ := info["item"].(map[string]any)
	if item["kind"] != "album" || item["name"] != "Rome" || item["count"] != float64(2) || item["sort"] != "added" {
		t.Fatalf("info: %+v", info)
	}
	// Photos in the album's order, without place or camera.
	page := decodeJSONBody[publicAlbumPage](t, e.public(t, "GET", base+"/photos", "", nil))
	if len(page.Photos) != 2 || page.Photos[0]["id"] != a || page.Photos[1]["id"] != b || page.Next != nil {
		t.Fatalf("photos: %+v", page)
	}
	for _, k := range []string{"latitude", "longitude", "camera", "path", "albums"} {
		if _, ok := page.Photos[0][k]; ok {
			t.Fatalf("%s given away: %+v", k, page.Photos[0])
		}
	}
	p1 := decodeJSONBody[publicAlbumPage](t, e.public(t, "GET", base+"/photos?limit=1", "", nil))
	if len(p1.Photos) != 1 || p1.Next == nil {
		t.Fatalf("page 1: %+v", p1)
	}
	if p2 := decodeJSONBody[publicAlbumPage](t, e.public(t, "GET", base+"/photos?limit=1&cursor="+url.QueryEscape(*p1.Next), "", nil)); len(p2.Photos) != 1 || p2.Photos[0]["id"] != b {
		t.Fatalf("page 2: %+v", p2)
	}

	// Thumbnails and content only for photos in the album.
	if r := e.public(t, "GET", base+"/photos/"+a+"/thumbnail?size=s", "", nil); r.StatusCode != 200 {
		t.Fatalf("thumbnail: %d %+v", r.StatusCode, decodeError(t, r))
	}
	for _, path := range []string{"/photos/" + c + "/thumbnail", "/photos/" + c + "/content"} {
		if r := e.public(t, "GET", base+path, "", nil); r.StatusCode != 404 {
			t.Fatalf("%s outside the album: %d", path, r.StatusCode)
		}
	}
	// Nor is it a folder link.
	if r := e.public(t, "GET", base+"/children", "", nil); r.StatusCode != 404 {
		t.Fatalf("children: %d", r.StatusCode)
	}
	if r := e.public(t, "GET", base+"/content?path=/rome.jpg", "", nil); r.StatusCode != 404 {
		t.Fatalf("content by path: %d", r.StatusCode)
	}
	cr := e.public(t, "GET", base+"/photos/"+a+"/content", "", nil)
	got, _ := io.ReadAll(cr.Body)
	ex, err := imagemeta.Decode(bytes.NewReader(got))
	if err != nil {
		t.Fatal(err)
	}
	if cr.StatusCode != 200 || len(got) != len(rome) || ex.GPS.Latitude() != 0 || !strings.HasPrefix(cr.Header.Get("Content-Disposition"), "inline") {
		t.Fatalf("content: %d, latitude %v, %v", cr.StatusCode, ex.GPS.Latitude(), cr.Header)
	}
	if d := e.public(t, "GET", base+"/photos/"+a+"/content?download=1", "", nil); !strings.HasPrefix(d.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("download: %v", d.Header)
	}

	// Download all: names made unique, place left out.
	all := unzip(t, e.public(t, "GET", base+"/zip", "", nil))
	if len(all) != 2 || all["rome.jpg"] == nil || all["rome (2).jpg"] == nil {
		t.Fatalf("zip names: %v", slices.Collect(func(yield func(string) bool) {
			for k := range all {
				yield(k)
			}
		}))
	}
	if ex, _ := imagemeta.Decode(bytes.NewReader(all["rome.jpg"])); ex.GPS.Latitude() != 0 {
		t.Fatal("zip kept the location")
	}
	// Some: a form post. Photos not in the album are skipped.
	form := url.Values{"ids": {b, c}}
	req, _ := http.NewRequest("POST", e.srv.URL+base+"/zip", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if some := unzip(t, resp); len(some) != 1 || some["rome.jpg"] == nil {
		t.Fatalf("selection: %d files", len(some))
	}

	// The link follows the album: a removed photo is gone from it.
	e.do(t, "POST", "/api/v1/albums/"+album.ID+"/photos/remove", `{"ids":["`+b+`"]}`, nil)
	if r := e.public(t, "GET", base+"/photos/"+b+"/thumbnail", "", nil); r.StatusCode != 404 {
		t.Fatalf("removed photo: %d", r.StatusCode)
	}
	list = decodeJSONBody[struct{ Shares []shareDTO }](t, e.do(t, "GET", "/api/v1/shares", "", nil))
	if list.Shares[0].Downloads != 3 {
		t.Fatalf("downloads: %d", list.Shares[0].Downloads)
	}
	// Deleting the album deletes its links.
	e.do(t, "DELETE", "/api/v1/albums/"+album.ID, "", nil)
	if r := e.public(t, "GET", base, "", nil); r.StatusCode != 404 {
		t.Fatalf("after deleting the album: %d", r.StatusCode)
	}
	if l := decodeJSONBody[struct{ Shares []shareDTO }](t, e.do(t, "GET", "/api/v1/shares", "", nil)); len(l.Shares) != 0 {
		t.Fatalf("links left: %+v", l)
	}
}

func TestAlbumShareIsolationAndPassword(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	album := decodeJSONBody[albumDTO](t, e.do(t, "POST", "/api/v1/albums", `{"name":"Secret"}`, nil))
	sh := decodeJSONBody[shareDTO](t, e.do(t, "POST", "/api/v1/albums/"+album.ID+"/shares", `{"password":"correct horse"}`, nil))
	jar, _ := cookiejar.New(nil)
	e.client = &http.Client{Jar: jar}
	e.loginAs(t, "bob")
	for _, m := range []string{"POST", "GET"} {
		if r := e.do(t, m, "/api/v1/albums/"+album.ID+"/shares", `{}`, nil); r.StatusCode != 404 {
			t.Fatalf("%s someone else's album links: %d", m, r.StatusCode)
		}
	}
	base := "/api/v1/public/shares/" + tokenOf(sh)
	info := decodeJSONBody[map[string]any](t, e.public(t, "GET", base, "", nil))
	if info["password_required"] != true || info["item"] != nil {
		t.Fatalf("locked info: %+v", info)
	}
	for _, p := range []string{"/photos", "/zip"} {
		if r := e.public(t, "GET", base+p, "", nil); r.StatusCode != 401 && r.StatusCode != 403 {
			t.Fatalf("%s while locked: %d", p, r.StatusCode)
		}
	}
	tok := decodeJSONBody[struct {
		AccessToken string `json:"access_token"`
	}](t, e.public(t, "POST", base+"/unlock", `{"password":"correct horse"}`, nil)).AccessToken
	if r := e.public(t, "GET", base+"/photos", "", map[string]string{"Kumokeep-Share-Access": tok}); r.StatusCode != 200 {
		t.Fatalf("unlocked: %d", r.StatusCode)
	}
	// The form post carries the access token in the body.
	req, _ := http.NewRequest("POST", e.srv.URL+base+"/zip", strings.NewReader(url.Values{"access": {tok}, "ids": {"x"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 { // an empty zip: x isn't in the album
		t.Fatalf("form unlock: %d", resp.StatusCode)
	}
}

func TestFolderShareZip(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	root := e.rootID(t)
	dir := e.mkdirAt(t, root, "Project")
	sub := e.mkdirAt(t, dir, "docs")
	e.uploadAt(t, dir, "a.txt", "aaa")
	e.uploadAt(t, sub, "b.txt", "bbb")
	e.uploadAt(t, root, "outside.txt", "no")
	base := "/api/v1/public/shares/" + tokenOf(e.share(t, dir, `{}`))
	r := e.public(t, "GET", base+"/zip", "", nil)
	if cd := r.Header.Get("Content-Disposition"); !strings.Contains(cd, `Project.zip`) {
		t.Fatalf("disposition: %s", cd)
	}
	got := unzip(t, r)
	if len(got) != 2 || string(got["a.txt"]) != "aaa" || string(got["docs/b.txt"]) != "bbb" {
		t.Fatalf("folder zip: %v", got)
	}
	if got := unzip(t, e.public(t, "GET", base+"/zip?path=/docs", "", nil)); len(got) != 1 || string(got["b.txt"]) != "bbb" {
		t.Fatalf("subfolder zip: %v", got)
	}
	if r := e.public(t, "GET", base+"/zip?path=/..", "", nil); r.StatusCode != 404 {
		t.Fatalf("escape: %d", r.StatusCode)
	}
	if r := e.public(t, "GET", base+"/zip?path=/a.txt", "", nil); r.StatusCode == 200 {
		t.Fatalf("zip of a file: %d", r.StatusCode)
	}
}

func TestUniqueName(t *testing.T) {
	used := map[string]bool{}
	for _, c := range []struct{ in, want string }{
		{"a.jpg", "a.jpg"}, {"A.JPG", "A (2).JPG"}, {"a.jpg", "a (3).jpg"}, {".env", ".env"}, {".env", ".env (2)"}, {"x/a.jpg", "x/a.jpg"},
	} {
		if got := uniqueName(used, c.in); got != c.want {
			t.Errorf("%s: %s, want %s", c.in, got, c.want)
		}
	}
}
