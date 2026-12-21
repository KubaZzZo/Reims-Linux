package share

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"syscall"
)

func splitPath(u *url.URL) ([]string, error) {
	if u.RawQuery != "" || u.Fragment != "" || u.User != nil || !strings.HasPrefix(u.Path, "/") || strings.Contains(strings.ToLower(u.EscapedPath()), "%2f") {
		return nil, denied
	}
	if u.Path == "/" {
		return nil, nil
	}
	parts := strings.Split(strings.TrimSuffix(u.Path[1:], "/"), "/")
	if len(parts) > 128 {
		return nil, denied
	}
	for _, part := range parts {
		if !component(part) {
			return nil, denied
		}
	}
	return parts, nil
}

func (e exports) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	err := e.request(w, r)
	if err == nil {
		return
	}
	code := http.StatusInternalServerError
	switch {
	case errors.Is(err, denied):
		code = http.StatusForbidden
	case errors.Is(err, os.ErrNotExist):
		code = http.StatusNotFound
	case errors.Is(err, os.ErrExist):
		code = http.StatusPreconditionFailed
	case errors.Is(err, conflict):
		code = http.StatusConflict
	}
	http.Error(w, http.StatusText(code), code)
}

func (e exports) request(w http.ResponseWriter, r *http.Request) error {
	parts, err := splitPath(r.URL)
	if err != nil {
		return err
	}
	var g *grant
	if len(parts) > 0 {
		var ok bool
		g, ok = e[parts[0]]
		if !ok {
			return os.ErrNotExist
		}
	}
	if r.Method == "OPTIONS" {
		methods := "OPTIONS, GET, HEAD, PROPFIND"
		if g != nil && g.writable {
			methods += ", PUT, MKCOL, MOVE, DELETE"
		}
		w.Header().Set("Allow", methods)
		w.Header().Set("DAV", "1")
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	if r.Method == "PROPFIND" {
		depth := r.Header.Get("Depth")
		if depth != "0" && depth != "1" {
			return denied
		}
		return e.find(w, parts, depth == "1")
	}
	if len(parts) < 2 {
		return denied
	}
	parent, name, release, err := g.parent(parts)
	if err != nil {
		return err
	}
	defer release()
	if r.Method == "GET" || r.Method == "HEAD" {
		content, st, closeContent, err := g.openContent(parent, name, r.Method == "GET")
		if err != nil {
			return err
		}
		defer closeContent()
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, name, st.ModTime(), content)
		return nil
	}
	if !g.writable {
		return denied
	}
	replaced := false
	switch r.Method {
	case "PUT":
		if r.Header.Get("Content-Range") != "" || strings.HasSuffix(r.URL.Path, "/") {
			return denied
		}
		replaced, err = g.upload(parent, name, r.Body, r.Header.Get("If-None-Match") != "*")
	case "MKCOL":
		var f *os.File
		f, err = child(parent, name, readAttributes, fileCreate, directory, shareRW)
		if err == nil {
			err = f.Close()
		} else if errors.Is(err, os.ErrExist) {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return nil
		}
	case "DELETE", "MOVE":
		f, errOpen := child(parent, name, deleteAccess|readAttributes, fileOpen, 0, shareRW)
		if errOpen != nil {
			return errOpen
		}
		defer f.Close()
		if r.Method == "DELETE" {
			err = remove(f)
			replaced = true
		} else {
			replaced, err = g.move(r, parts[0], f)
		}
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return nil
	}
	if err != nil {
		return err
	}
	if replaced {
		w.WriteHeader(http.StatusNoContent)
	} else {
		w.WriteHeader(http.StatusCreated)
	}
	return nil
}

// Windows cannot replace a file held open for reading. Take small snapshots
// under the same grant lock as PUT so even a slow client cannot pin the file.
func (g *grant) openContent(parent *os.File, name string, get bool) (io.ReadSeeker, os.FileInfo, func(), error) {
	g.commit.RLock()
	defer g.commit.RUnlock()
	f, err := child(parent, name, syscall.GENERIC_READ, fileOpen, 0, syscall.FILE_SHARE_READ)
	if err != nil {
		return nil, nil, nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, nil, err
	}
	if !st.Mode().IsRegular() {
		f.Close()
		return nil, nil, nil, denied
	}
	if !get || !g.writable || st.Size() > SnapshotLimit {
		return f, st, func() { f.Close() }, nil
	}
	data := make([]byte, st.Size())
	_, err = io.ReadFull(f, data)
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, nil, nil, err
	}
	return bytes.NewReader(data), st, func() {}, nil
}

func (g *grant) parent(parts []string) (*os.File, string, func(), error) {
	base := g.root.last()
	c, err := walk(base, parts[1:len(parts)-1])
	if err != nil {
		return nil, "", nil, err
	}
	if len(c) > 0 {
		base = c.last()
	}
	return base, parts[len(parts)-1], c.close, nil
}

func (g *grant) move(r *http.Request, share string, src *os.File) (bool, error) {
	u, err := url.Parse(r.Header.Get("Destination"))
	if err != nil || (u.IsAbs() || u.Host != "") && (u.Scheme != "https" || u.Host != r.Host) {
		return false, denied
	}
	parts, err := splitPath(u)
	if err != nil || len(parts) < 2 || parts[0] != share {
		return false, denied
	}
	parent, name, release, err := g.parent(parts)
	if err != nil {
		return false, err
	}
	defer release()
	exists, err := destination(parent, name)
	if err != nil {
		return false, err
	}
	if exists && r.Header.Get("Overwrite") == "F" {
		return false, os.ErrExist
	}
	return exists, rename(src, parent, name, exists)
}

func (m *multistatus) add(path string, st os.FileInfo, writable bool) {
	p := properties{Writable: writable}
	if st != nil {
		p.Modified = st.ModTime().UTC().Format(http.TimeFormat)
		p.Size = st.Size()
	}
	if st == nil || st.IsDir() {
		path += "/"
		p.Collection = &struct{}{}
	}
	m.Responses = append(m.Responses, response{Href: (&url.URL{Path: path}).EscapedPath(), Props: p, Status: "HTTP/1.1 200 OK"})
}

func (e exports) find(w http.ResponseWriter, parts []string, list bool) error {
	var m multistatus
	if len(parts) == 0 {
		m.add("", nil, false)
		if list {
			for name, g := range e {
				m.add("/"+name, nil, g.writable)
			}
		}
	} else {
		g := e[parts[0]]
		base, name := g.root.last(), ""
		if len(parts) > 1 {
			var release func()
			var err error
			base, name, release, err = g.parent(parts)
			if err != nil {
				return err
			}
			defer release()
		}
		f, err := child(base, name, syscall.GENERIC_READ, fileOpen, 0, shareRW)
		if err != nil {
			return err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return err
		}
		path := "/" + strings.Join(parts, "/")
		m.add(path, st, g.writable)
		if list && st.IsDir() {
			names, err := f.Readdirnames(-1)
			if err != nil {
				return err
			}
			for _, entry := range names {
				if !component(entry) {
					continue
				}
				item, err := child(f, entry, readAttributes, fileOpen, 0, shareRW)
				if err != nil {
					continue
				}
				st, err := item.Stat()
				item.Close()
				if err != nil {
					continue
				}
				m.add(path+"/"+entry, st, g.writable)
			}
		}
	}
	slices.SortFunc(m.Responses[1:], func(a, b response) int { return strings.Compare(a.Href, b.Href) })
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(http.StatusMultiStatus)
	io.WriteString(w, xml.Header)
	xml.NewEncoder(w).Encode(m)
	return nil
}
