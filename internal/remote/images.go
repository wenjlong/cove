package remote

import (
	"bytes"
	"container/list"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"cove/internal/config"
	"cove/internal/core"

	"github.com/egoist/mygo/ui/markdown/parser"
	_ "golang.org/x/image/bmp"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	maxMessageImageBytes     = 10 << 20
	thumbnailPassThroughSize = 200 << 10
	defaultThumbnailQuality  = 82
	minThumbnailDim          = 64
	maxThumbnailDim          = 2048
	thumbnailCacheMaxBytes   = 32 << 20
	thumbnailCacheMaxEntries = 64
)

type messageImage struct {
	core.MessageImage
	root string
	path string
}

type imageServeOptions struct {
	maxDim  int
	quality int
}

type cachedThumbnail struct {
	key  string
	data []byte
	mime string
	etag string
}

// imageThumbnailCache bounds in-memory resized thumbnails on the host so repeated
// mobile requests or multiple devices do not re-encode the same source image.
type imageThumbnailCache struct {
	mu         sync.Mutex
	maxBytes   int
	maxEntries int
	totalBytes int
	order      *list.List
	entries    map[string]*list.Element
}

func newImageThumbnailCache(maxBytes, maxEntries int) *imageThumbnailCache {
	return &imageThumbnailCache{
		maxBytes:   maxBytes,
		maxEntries: maxEntries,
		order:      list.New(),
		entries:    make(map[string]*list.Element),
	}
}

func (c *imageThumbnailCache) get(key string) (cachedThumbnail, bool) {
	if c == nil {
		return cachedThumbnail{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.entries[key]; ok {
		c.order.MoveToFront(elem)
		return elem.Value.(cachedThumbnail), true
	}
	return cachedThumbnail{}, false
}

func (c *imageThumbnailCache) put(item cachedThumbnail) {
	if c == nil || len(item.data) == 0 || len(item.data) > c.maxBytes || c.maxEntries <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.entries[item.key]; ok {
		old := elem.Value.(cachedThumbnail)
		c.totalBytes -= len(old.data)
		elem.Value = item
		c.totalBytes += len(item.data)
		c.order.MoveToFront(elem)
	} else {
		elem := c.order.PushFront(item)
		c.entries[item.key] = elem
		c.totalBytes += len(item.data)
	}
	for c.totalBytes > c.maxBytes || len(c.entries) > c.maxEntries {
		back := c.order.Back()
		if back == nil {
			break
		}
		evicted := c.order.Remove(back).(cachedThumbnail)
		delete(c.entries, evicted.key)
		c.totalBytes -= len(evicted.data)
	}
}

func messageImages(thread core.Thread, message core.Message) []messageImage {
	var images []messageImage
	positions := make(map[string]int)
	appendImage := func(key, alt, remoteURL, root, path, markup string) {
		if index, ok := positions[key]; ok {
			// Tool output may already have registered this file before the prose.
			if images[index].Markdown == "" && markup != "" {
				images[index].Markdown = markup
				images[index].Alt = alt
			}
			return
		}
		positions[key] = len(images)
		hash := sha256.Sum256([]byte(key))
		images = append(images, messageImage{
			MessageImage: core.MessageImage{ID: hex.EncodeToString(hash[:16]), Alt: alt, URL: remoteURL, Markdown: markup},
			root:         root, path: path,
		})
	}

	roots := []string{thread.WorktreePath}
	if prefs, err := config.DefaultPath(); err == nil {
		roots = append(roots, filepath.Join(filepath.Dir(prefs), "media"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		roots = append(roots, filepath.Join(home, ".codex", "generated_images"))
	}
	// Canonicalize root directories so macOS symlinks (e.g. /var -> /private/var)
	// match resolved agent paths without weakening os.OpenRoot leaf confinement.
	canonRoots := make([]string, 0, len(roots))
	for _, root := range roots {
		if !filepath.IsAbs(root) {
			continue
		}
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			canonRoots = append(canonRoots, filepath.Clean(resolved))
		} else {
			canonRoots = append(canonRoots, filepath.Clean(root))
		}
	}
	appendLocal := func(path, alt, markup string, attached bool) {
		if !filepath.IsAbs(path) {
			if !filepath.IsAbs(thread.WorktreePath) {
				return
			}
			path = filepath.Join(thread.WorktreePath, path)
		}
		path = filepath.Clean(path)
		if alt == "" {
			alt = filepath.Base(path)
		}
		if attached {
			dir := filepath.Dir(path)
			if resolved, err := filepath.EvalSymlinks(dir); err == nil {
				dir = filepath.Clean(resolved)
			}
			appendImage(filepath.Join(dir, filepath.Base(path)), alt, "", dir, filepath.Base(path), markup)
			return
		}
		// An Agent can write arbitrary Markdown. Resolve parent directory symlinks
		// only, then open images through os.OpenRoot so leaf symlinks cannot escape.
		candidatePath := path
		if resolvedDir, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
			candidatePath = filepath.Join(filepath.Clean(resolvedDir), filepath.Base(path))
		}
		for _, root := range canonRoots {
			if rel, err := filepath.Rel(root, path); err == nil && filepath.IsLocal(rel) && rel != "." {
				appendImage(candidatePath, alt, "", root, rel, markup)
				return
			}
			if candidatePath != path {
				if rel, err := filepath.Rel(root, candidatePath); err == nil && filepath.IsLocal(rel) && rel != "." {
					appendImage(candidatePath, alt, "", root, rel, markup)
					return
				}
			}
		}
	}
	for _, path := range message.ImageFiles {
		appendLocal(path, "", "", message.Role == "user")
	}
	if !strings.Contains(message.Text, "[") {
		return images
	}
	doc := parser.Parse(message.Text)
	for i := 0; i < doc.Len(); i++ {
		inlines := doc.Inlines(i)
		for j, node := range inlines {
			if (node.Kind != parser.Image && node.Kind != parser.Link) || node.Pending {
				continue
			}
			markup := ""
			if node.Kind == parser.Image {
				markup = message.Text[node.Start:node.End]
			}
			alt := parser.PlainText(inlines[j+1 : node.Next])
			dest, err := url.Parse(node.Dest)
			if err != nil {
				continue
			}
			if node.Kind == parser.Link {
				switch strings.ToLower(filepath.Ext(dest.Path)) {
				case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp":
				default:
					continue
				}
				if dest.Scheme != "" && dest.Scheme != "file" {
					continue
				}
			}
			switch dest.Scheme {
			case "https":
				if dest.Hostname() != "" && dest.User == nil {
					appendImage(dest.String(), alt, dest.String(), "", "", markup)
				}
			case "file":
				if dest.Host == "" || strings.EqualFold(dest.Host, "localhost") {
					path := dest.Path
					if runtime.GOOS == "windows" && len(path) > 2 && path[0] == '/' && path[2] == ':' {
						path = path[1:]
					}
					appendLocal(filepath.FromSlash(path), alt, markup, false)
				}
			case "":
				if dest.Host == "" && dest.Path != "" {
					appendLocal(filepath.FromSlash(dest.Path), alt, markup, false)
				}
			}
		}
	}
	return images
}

// populateImageDimensions reads only image headers through the scoped root handle so
// mobile clients can reserve exact aspect-ratio slots without decoding full pixel buffers.
func populateImageDimensions(img *messageImage) {
	if img == nil || img.root == "" || img.path == "" {
		return
	}
	root, err := os.OpenRoot(img.root)
	if err != nil {
		return
	}
	defer root.Close()
	info, err := root.Stat(img.path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxMessageImageBytes {
		return
	}
	file, err := root.Open(img.path)
	if err != nil {
		return
	}
	defer file.Close()
	var head [64 << 10]byte
	n, _ := io.ReadFull(file, head[:min(int64(len(head)), info.Size())])
	if n <= 0 {
		return
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(head[:n]))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return
	}
	w, h := cfg.Width, cfg.Height
	if format == "jpeg" {
		if orient := parseJPEGExifOrientation(head[:n]); orient >= 5 && orient <= 8 {
			w, h = h, w
		}
	}
	img.Width = w
	img.Height = h
}

func parseImageServeOptions(r *http.Request) imageServeOptions {
	if r == nil {
		return imageServeOptions{}
	}
	q := r.URL.Query()
	var opts imageServeOptions
	if rawW := strings.TrimSpace(q.Get("w")); rawW != "" {
		if w, err := strconv.Atoi(rawW); err == nil && w > 0 {
			opts.maxDim = min(max(w, minThumbnailDim), maxThumbnailDim)
		}
	}
	if opts.maxDim > 0 {
		opts.quality = defaultThumbnailQuality
		if rawQ := strings.TrimSpace(q.Get("q")); rawQ != "" {
			if qual, err := strconv.Atoi(rawQ); err == nil && qual > 0 {
				opts.quality = min(max(qual, 50), 95)
			}
		}
	}
	return opts
}

func (s *Server) handleMessageImage(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	opts := parseImageServeOptions(r)
	thread, err := s.engine.ThreadByID(r.PathValue("id"))
	if err == nil {
		for _, message := range thread.Messages {
			if message.ID != r.PathValue("message") {
				continue
			}
			for _, image := range messageImages(thread, message) {
				if image.ID == r.PathValue("image") && image.root != "" &&
					serveMessageImageWithOptions(w, r, image, opts, s.thumbs) {
					return
				}
			}
			break
		}
	}
	writeJSONError(w, http.StatusNotFound, "image not found")
}

func serveMessageImage(w http.ResponseWriter, image messageImage) bool {
	return serveMessageImageWithOptions(w, nil, image, imageServeOptions{}, nil)
}

func serveMessageImageWithOptions(
	w http.ResponseWriter,
	r *http.Request,
	img messageImage,
	opts imageServeOptions,
	cache *imageThumbnailCache,
) bool {
	root, err := os.OpenRoot(img.root)
	if err != nil {
		return false
	}
	defer root.Close()
	info, err := root.Stat(img.path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxMessageImageBytes {
		return false
	}
	file, err := root.Open(img.path)
	if err != nil {
		return false
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxMessageImageBytes {
		return false
	}
	var header [512]byte
	n, err := io.ReadFull(file, header[:min(int64(len(header)), info.Size())])
	if err != nil {
		return false
	}
	mime := http.DetectContentType(header[:n])
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp":
	default:
		return false
	}

	etag := imageETag(img.root, img.path, info.Size(), info.ModTime().UnixNano(), opts)
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r != nil && etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return true
	}

	// Serve resized previews on demand for non-GIF images while keeping small images
	// untouched and falling back cleanly to the original stream if decoding fails.
	if opts.maxDim > 0 && mime != "image/gif" {
		cacheKey := fmt.Sprintf("%s|%s|%d|%d|%d|%d", img.root, img.path, info.Size(), info.ModTime().UnixNano(), opts.maxDim, opts.quality)
		if cached, ok := cache.get(cacheKey); ok {
			w.Header().Set("Content-Type", cached.mime)
			w.Header().Set("Content-Length", strconv.Itoa(len(cached.data)))
			_, _ = w.Write(cached.data)
			return true
		}
		raw := make([]byte, info.Size())
		copy(raw, header[:n])
		if _, err := io.ReadFull(file, raw[n:]); err != nil {
			return false
		}
		if thumbData, thumbMIME, ok := buildThumbnail(raw, mime, opts); ok {
			cache.put(cachedThumbnail{key: cacheKey, data: thumbData, mime: thumbMIME, etag: etag})
			w.Header().Set("Content-Type", thumbMIME)
			w.Header().Set("Content-Length", strconv.Itoa(len(thumbData)))
			_, _ = w.Write(thumbData)
			return true
		}
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
		_, _ = w.Write(raw)
		return true
	}

	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	if _, err := w.Write(header[:n]); err != nil {
		return true
	}
	// Bound the response to the validated size even if the file grows during transfer.
	_, _ = io.CopyN(w, file, info.Size()-int64(n))
	return true
}

func imageETag(root, path string, size, modNano int64, opts imageServeOptions) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s\x00%s\x00%d\x00%d\x00%d\x00%d", root, path, size, modNano, opts.maxDim, opts.quality)
	return `"` + hex.EncodeToString(h.Sum(nil)[:16]) + `"`
}

func etagMatches(header, etag string) bool {
	if strings.TrimSpace(header) == "" {
		return false
	}
	for _, part := range strings.Split(header, ",") {
		cand := strings.TrimSpace(part)
		cand = strings.TrimPrefix(cand, "W/")
		if cand == "*" || cand == etag {
			return true
		}
	}
	return false
}

func buildThumbnail(raw []byte, origMIME string, opts imageServeOptions) ([]byte, string, bool) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, "", false
	}
	orient := 1
	if format == "jpeg" {
		orient = parseJPEGExifOrientation(raw)
	}
	effW, effH := cfg.Width, cfg.Height
	if orient >= 5 && orient <= 8 {
		effW, effH = effH, effW
	}
	if max(effW, effH) <= opts.maxDim && len(raw) <= thumbnailPassThroughSize && orient == 1 {
		return nil, "", false
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, "", false
	}
	if orient >= 2 && orient <= 8 {
		src = applyExifOrientation(src, orient)
	}
	bounds := src.Bounds()
	srcW, srcH := bounds.Dx(), bounds.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil, "", false
	}
	dstW, dstH := srcW, srcH
	if max(srcW, srcH) > opts.maxDim {
		if srcW >= srcH {
			dstW = opts.maxDim
			dstH = max(1, (srcH*opts.maxDim+srcW/2)/srcW)
		} else {
			dstH = opts.maxDim
			dstW = max(1, (srcW*opts.maxDim+srcH/2)/srcH)
		}
	}
	var out image.Image = src
	if dstW != srcW || dstH != srcH {
		dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
		xdraw.BiLinear.Scale(dst, dst.Bounds(), src, bounds, xdraw.Over, nil)
		out = dst
	}

	var buf bytes.Buffer
	outMIME := "image/jpeg"
	if isOpaqueImage(out) {
		if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: opts.quality}); err != nil {
			return nil, "", false
		}
	} else {
		outMIME = "image/png"
		enc := png.Encoder{CompressionLevel: png.DefaultCompression}
		if err := enc.Encode(&buf, out); err != nil {
			return nil, "", false
		}
	}
	// If re-encoding did not shrink either dimensions or byte size, keep the original file.
	if buf.Len() >= len(raw) && dstW == srcW && dstH == srcH && orient == 1 && outMIME == origMIME {
		return nil, "", false
	}
	return buf.Bytes(), outMIME, true
}

func isOpaqueImage(img image.Image) bool {
	if op, ok := img.(interface{ Opaque() bool }); ok {
		return op.Opaque()
	}
	return false
}

// parseJPEGExifOrientation reads the TIFF Orientation tag (0x0112) from a JPEG APP1 Exif header.
func parseJPEGExifOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}
	offset := 2
	for offset+4 <= len(data) {
		if data[offset] != 0xFF {
			break
		}
		marker := data[offset+1]
		if marker == 0xDA || marker == 0xD9 {
			break
		}
		segLen := int(binary.BigEndian.Uint16(data[offset+2 : offset+4]))
		if segLen < 2 || offset+2+segLen > len(data) {
			break
		}
		if marker == 0xE1 && segLen >= 16 {
			seg := data[offset+4 : offset+2+segLen]
			if bytes.HasPrefix(seg, []byte("Exif\x00\x00")) {
				return parseTIFFOrientation(seg[6:])
			}
		}
		offset += 2 + segLen
	}
	return 1
}

func parseTIFFOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 1
	}
	if order.Uint16(tiff[2:4]) != 42 {
		return 1
	}
	ifdOff := int(order.Uint32(tiff[4:8]))
	if ifdOff < 8 || ifdOff+2 > len(tiff) {
		return 1
	}
	entries := int(order.Uint16(tiff[ifdOff : ifdOff+2]))
	for i := 0; i < entries; i++ {
		pos := ifdOff + 2 + i*12
		if pos+12 > len(tiff) {
			break
		}
		if order.Uint16(tiff[pos:pos+2]) == 0x0112 {
			val := int(order.Uint16(tiff[pos+8 : pos+10]))
			if val >= 1 && val <= 8 {
				return val
			}
			return 1
		}
	}
	return 1
}

func applyExifOrientation(src image.Image, orient int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	var dst *image.NRGBA
	if orient >= 5 && orient <= 8 {
		dst = image.NewNRGBA(image.Rect(0, 0, h, w))
	} else {
		dst = image.NewNRGBA(image.Rect(0, 0, w, h))
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := src.At(b.Min.X+x, b.Min.Y+y)
			switch orient {
			case 2:
				dst.Set(w-1-x, y, c)
			case 3:
				dst.Set(w-1-x, h-1-y, c)
			case 4:
				dst.Set(x, h-1-y, c)
			case 5:
				dst.Set(y, x, c)
			case 6:
				dst.Set(h-1-y, x, c)
			case 7:
				dst.Set(h-1-y, w-1-x, c)
			case 8:
				dst.Set(y, w-1-x, c)
			default:
				dst.Set(x, y, c)
			}
		}
	}
	return dst
}
