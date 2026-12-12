package artifact

import "testing"

func TestCanonicalImageMIME(t *testing.T) {
	if mime, ext, ok := CanonicalImageMIME("IMAGE/JPEG; charset=x"); !ok || mime != "image/jpeg" || ext != "jpg" {
		t.Errorf("CanonicalImageMIME(jpeg) = %q, %q, %v", mime, ext, ok)
	}
	if _, _, ok := CanonicalImageMIME("image/svg+xml"); ok {
		t.Error("CanonicalImageMIME(svg) accepted")
	}
}
