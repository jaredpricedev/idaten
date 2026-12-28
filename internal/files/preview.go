package files

import "io"

// Preview measures a picture and, for one worth previewing, renders its thumbnail, the same way an upload does.
// The importer uses it; width and height are nil for anything that is not a readable picture.
func Preview(r io.ReadSeeker, mimeType string) (thumb []byte, width, height *int) {
	w, h, ok := dimensions(r, mimeType)
	if !ok {
		return nil, nil, nil
	}
	if mimeType != "image/webp" && int64(w)*int64(h) <= maxPixels {
		if b, _, err := render(r, mimeType, thumbEdge, false); err == nil {
			thumb = b
		}
	}
	return thumb, &w, &h
}
