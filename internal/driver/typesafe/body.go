package typesafe

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"image"
	_ "image/jpeg" // JPEG headers for image.DecodeConfig
	_ "image/png"  // PNG headers for image.DecodeConfig
	"io"
	"mime"
	"mime/multipart"
	"strings"

	"github.com/klauspost/compress/zstd"

	"github.com/patrickbrandao/white-wizard/internal/core"
	"github.com/patrickbrandao/white-wizard/internal/driver"
)

// Limits of images (documented, images "Limits").
const (
	zstdMaxWindow = 8 << 20
	maxImageFile  = 16 << 20
	minImageSide  = 280
	maxImageSide  = 1568
	maxRefBytes   = 1024
	maxRefsBytes  = 65536
	imagesHeader  = "typesafe-danger-zone-images"
	partRequest   = "request"
	tooLargeText  = "Request body is too large; the limit is 32 MiB."
	malformedText = "Malformed compressed request body."
)

// inflate undoes the Content-Encoding (documented: gzip, x-gzip or zstd
// with a window of at most 8 MiB; the 32 MiB limit holds for the
// decompressed body too; a malformed body is a 400).
func inflate(enc string, body []byte) ([]byte, *core.Error) {
	var r io.Reader
	if enc == "zstd" {
		zr, err := zstd.NewReader(bytes.NewReader(body), zstd.WithDecoderMaxWindow(zstdMaxWindow), zstd.WithDecoderConcurrency(1))
		if err != nil {
			return nil, usageError(400, malformedText)
		}
		defer zr.Close()
		r = zr
	} else {
		zr, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil, usageError(400, malformedText)
		}
		r = zr
	}
	out, err := io.ReadAll(io.LimitReader(r, maxBodySize+1))
	switch {
	case err != nil:
		return nil, usageError(400, malformedText)
	case len(out) > maxBodySize:
		return nil, &core.Error{Kind: core.ErrRequestTooLarge, Message: tooLargeText}
	}
	return out, nil
}

// filePart is one image part of a multipart request.
type filePart struct {
	data []byte
}

func multipartError(why string) *core.Error {
	return usageError(400, "Invalid multipart request: "+why)
}

// readMultipart reads a multipart/form-data request (documented, images
// "Over HTTP"): the first part is named request and holds the JSON; every
// other part is an image with a unique, non-empty name and an image
// content type.
func readMultipart(contentType string, body []byte) ([]byte, map[string]filePart, *core.Error) {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil || params["boundary"] == "" {
		return nil, nil, multipartError("the boundary is missing.")
	}
	mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	var request []byte
	parts := map[string]filePart{}
	for i := 0; ; i++ {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, multipartError("the body is malformed.")
		}
		data, err := io.ReadAll(part)
		if err != nil {
			return nil, nil, multipartError("the body is malformed.")
		}
		name := part.FormName()
		switch {
		case i == 0 && name != partRequest:
			return nil, nil, multipartError("the first part must be named request and hold the JSON body.")
		case i == 0:
			request = data
			continue
		case strings.TrimSpace(name) == "":
			return nil, nil, multipartError("every part needs a non-empty name.")
		case name == partRequest:
			return nil, nil, multipartError("the name request is reserved for the JSON body.")
		}
		if _, dup := parts[name]; dup {
			return nil, nil, multipartError("the part name '" + name + "' is used more than once.")
		}
		switch mediaType(part.Header.Get("Content-Type")) {
		case "", "image/png", "image/jpeg", "image/jpg", "application/octet-stream":
		default:
			return nil, nil, multipartError("the part '" + name + "' has an unsupported content type.")
		}
		parts[name] = filePart{data: data}
	}
	if request == nil {
		return nil, nil, multipartError("the first part must be named request and hold the JSON body.")
	}
	return request, parts, nil
}

func imageError(ref, why string) *core.Error {
	return usageError(400, "Asset '"+ref+"' was rejected: "+why)
}

// checkImage applies the image limits to one file (documented): PNG or
// JPEG, still, at most 16 MiB, each side from 280 to 1568 pixels. Too big
// is a 413, anything else a 400.
func checkImage(ref string, data []byte) *core.Error {
	if len(data) > maxImageFile {
		return &core.Error{Kind: core.ErrRequestTooLarge, Message: "Asset '" + ref + "' is over the 16 MiB limit of an image file."}
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	switch {
	case err != nil || format != "png" && format != "jpeg":
		return imageError(ref, "the file is not a valid PNG or JPEG image.")
	case format == "png" && animated(data):
		return imageError(ref, "animated PNGs are not supported.")
	case cfg.Width > maxImageSide || cfg.Height > maxImageSide:
		return &core.Error{Kind: core.ErrRequestTooLarge, Message: "Asset '" + ref + "' is larger than 1568 pixels on a side."}
	case cfg.Width < minImageSide || cfg.Height < minImageSide:
		return imageError(ref, "the image is smaller than 280 pixels on a side.")
	}
	return nil
}

// animated reports whether a PNG has an acTL chunk before its image data.
func animated(png []byte) bool {
	idat := bytes.Index(png, []byte("IDAT"))
	actl := bytes.Index(png, []byte("acTL"))
	return actl >= 0 && (idat < 0 || actl < idat)
}

// checkImages applies the rules of assets and Box questions (documented,
// images "Errors"): the opt-in header, the references, the bytes of each
// image and the multipart parts. It returns how many times the images are
// used, which the engine counts in the prompt.
func checkImages(p *parsed, parts map[string]filePart, multi bool, h driver.Headers) (int, *core.Error) {
	box := false
	for _, q := range p.questions {
		box = box || q.typ == typeBox
	}
	if len(p.assets) == 0 && !box && len(parts) == 0 {
		return 0, nil
	}
	if !strings.EqualFold(strings.TrimSpace(h.Get(imagesHeader)), "true") {
		return 0, usageError(400, "Images and Box questions are not turned on. Send the header TypeSafe-Danger-Zone-Images: true with each request that has an image or a Box question.")
	}
	var texts []string
	texts = append(texts, walk(p.state).strings...)
	for _, q := range p.questions {
		texts = append(texts, walk(q.instructions).strings...)
		texts = append(texts, walk(q.criteria).strings...)
	}
	uses, refBytes := 0, 0
	usedParts := map[string]bool{}
	for _, a := range p.assets {
		ref := a.key
		refBytes += len(ref)
		switch {
		case strings.TrimSpace(ref) == "":
			return 0, usageError(400, "An asset reference is empty.")
		case len(ref) > maxRefBytes || refBytes > maxRefsBytes:
			return 0, &core.Error{Kind: core.ErrRequestTooLarge, Message: "Asset references are too long: at most 1,024 bytes each and 65,536 bytes together."}
		}
		fs := entries(a.raw)
		var data []byte
		if raw, ok := field(fs, "part"); ok && kindOf(raw) == 's' {
			name := text(raw)
			fp, found := parts[name]
			switch {
			case !multi:
				return 0, imageError(ref, "part is only accepted in a multipart request.")
			case !found:
				return 0, imageError(ref, "the part '"+name+"' is missing.")
			case usedParts[name]:
				return 0, imageError(ref, "the part '"+name+"' is used by more than one asset.")
			}
			usedParts[name] = true
			data = fp.data
		} else {
			b64, _ := field(fs, "data_base64")
			format, hasFormat := field(fs, "format")
			if kindOf(b64) != 's' || !hasFormat || kindOf(format) != 's' {
				return 0, imageError(ref, "data_base64 and format are required.")
			}
			var err error
			if data, err = base64.StdEncoding.DecodeString(text(b64)); err != nil || len(data) == 0 {
				return 0, imageError(ref, "data_base64 is not valid base64.")
			}
		}
		if err := checkImage(ref, data); err != nil {
			return 0, err
		}
		n := 0
		for _, t := range texts {
			n += strings.Count(t, ref)
		}
		if n == 0 {
			return 0, imageError(ref, "the asset is not referenced in state, instructions or criteria.")
		}
		uses += n
	}
	for name := range parts {
		if !usedParts[name] {
			return 0, multipartError("the part '" + name + "' is not used by any asset.")
		}
	}
	return uses, nil
}
