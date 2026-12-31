package actions

import (
	"context"
	"time"

	"github.com/atotto/clipboard"
	pictures "golang.design/x/clipboard"
)

// Clip is what the clipboard holds: one of copied files, text or an image.
type Clip struct {
	Files []string
	Text  string
	Image []byte // PNG
}

// ReadClipboard reads the clipboard. Text wins over an image: programs like
// Excel copy a picture of the text beside it.
func ReadClipboard() (Clip, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	noPictures := pictures.Init()
	if noPictures == nil {
		if files, err := pictures.ReadFiles(ctx); err == nil && len(files) > 0 {
			return Clip{Files: files}, nil
		}
	}
	if text, err := clipboard.ReadAll(); err == nil && text != "" {
		return Clip{Text: text}, nil
	}
	if noPictures != nil {
		return Clip{}, noPictures
	}
	if b, err := pictures.Read(ctx, pictures.FmtImage); err == nil && len(b) > 0 {
		return Clip{Image: b}, nil
	}
	return Clip{}, nil
}
