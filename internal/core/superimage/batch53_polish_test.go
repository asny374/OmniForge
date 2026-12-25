package superimage

import "testing"

func TestBatch53CloseNilFileDoesNotPanic(t *testing.T) {
	var nilImg *Image
	if err := nilImg.Close(); err != nil {
		t.Fatalf("nil Image.Close returned error: %v", err)
	}
	img := &Image{}
	if err := img.Close(); err != nil {
		t.Fatalf("Image{file:nil}.Close returned error: %v", err)
	}
}
