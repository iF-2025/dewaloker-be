package market

import (
	"bytes"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/iF-2025/dewaloker-be/internal/vacancy"
)

const maxFile = 5 << 20

func (h *server) takeFileSlot(c *gin.Context) bool {
	select {
	case h.fileSlots <- struct{}{}:
		return true
	default:
		fail(c, 503, "Pemrosesan berkas sedang sibuk. Coba lagi sebentar.")
		return false
	}
}

func file(c *gin.Context) ([]byte, bool) {
	data, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxFile))
	if err == nil && len(data) > 0 {
		return data, true
	}
	var limit *http.MaxBytesError
	if errors.As(err, &limit) {
		fail(c, 413, "Ukuran berkas maksimal 5 MB.")
	} else {
		fail(c, 400, "Pilih berkas yang bisa dibaca.")
	}
	return nil, false
}

func (h *server) readPoster(c *gin.Context) {
	mime := c.ContentType()
	if mime != "image/png" && mime != "image/jpeg" {
		fail(c, 415, "Gunakan poster JPG atau PNG.")
		return
	}
	if !h.takeFileSlot(c) {
		return
	}
	defer func() { <-h.fileSlots }()
	body, ok := file(c)
	if !ok {
		return
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(body))
	if err != nil || mime != "image/"+format || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 20_000_000/cfg.Height {
		fail(c, 422, "Pilih poster JPG atau PNG yang valid dengan resolusi maksimal 20 megapiksel.")
		return
	}
	if h.model == nil {
		fail(c, 503, "Ekstraksi poster sedang tidak tersedia. Isi rincian secara manual.")
		return
	}
	result, err := h.model.Extract(c.Request.Context(), mime, body)
	switch {
	case errors.Is(err, vacancy.ErrMultipleVacancies):
		fail(c, 422, "Gunakan satu poster per posisi.")
	case errors.Is(err, vacancy.ErrInvalidPoster):
		fail(c, 422, "Poster tidak terbaca. Coba berkas JPG atau PNG lain.")
	case err != nil:
		fail(c, 503, "Ekstraksi poster sedang tidak tersedia. Isi rincian secara manual.")
	default:
		values := vacancy.Fields{}
		for _, name := range []string{"position", "company", "location", "requirements", "application", "deadline"} {
			evidence := result.Fields[name]
			if evidence.Source != "" {
				values[name] = evidence.Value
			}
		}
		c.JSON(200, gin.H{"fields": values})
	}
}

func (h *server) cvReview(c *gin.Context) {
	mime := c.ContentType()
	switch mime {
	case "application/pdf", "text/plain", "application/vnd.openxmlformats-officedocument.wordprocessingml.document":
	default:
		fail(c, 415, "Gunakan PDF, DOCX, atau TXT.")
		return
	}
	if !h.takeFileSlot(c) {
		return
	}
	defer func() { <-h.fileSlots }()
	body, ok := file(c)
	if !ok {
		return
	}
	if h.model == nil {
		fail(c, 503, "Analisis CV sedang tidak tersedia.")
		return
	}
	result, err := h.model.ReviewCV(c.Request.Context(), mime, body)
	var invalid InvalidDocument
	switch {
	case errors.As(err, &invalid):
		fail(c, 422, invalid.Message)
	case err != nil:
		fail(c, 503, "Analisis CV belum selesai. Coba lagi sebentar.")
	default:
		h.finishReview(c, result)
	}
}
