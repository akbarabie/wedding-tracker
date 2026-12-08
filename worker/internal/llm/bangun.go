package llm

import (
	"errors"
	"log/slog"

	"github.com/akbarabie/wedding-tracker/worker/internal/konfigurasi"
)

// ErrTidakAdaPenyedia dikembalikan bila tidak satu pun penyedia punya kunci. Worker tetap
// bisa berjalan (reminder tidak butuh AI), hanya pemrosesan nota yang tidak tersedia.
var ErrTidakAdaPenyedia = errors.New("llm: tidak ada kunci penyedia AI yang diisi")

// BangunRantai menyusun rantai dari konfigurasi. Urutan mengikuti LLM_URUTAN, dan penyedia
// tanpa kunci dilewati. Gemini dengan beberapa model menjadi beberapa entri berurutan.
func BangunRantai(cfg konfigurasi.LLM, log *slog.Logger) (*Rantai, error) {
	var daftar []Penyedia
	for _, nama := range cfg.Urutan {
		switch nama {
		case konfigurasi.PenyediaGemini:
			if cfg.Gemini.Kunci == "" {
				continue
			}
			for _, model := range cfg.Gemini.Model {
				g, err := BaruGemini(cfg.Gemini.Kunci.Nilai(), model, cfg.Gemini.LevelBerpikir)
				if err != nil {
					return nil, err
				}
				daftar = append(daftar, g)
			}
		case konfigurasi.PenyediaGroq:
			if cfg.Groq.Kunci == "" {
				continue
			}
			g, err := BaruGroq(cfg.Groq.Kunci.Nilai(), cfg.Groq.Model)
			if err != nil {
				return nil, err
			}
			daftar = append(daftar, g)
		case konfigurasi.PenyediaOpenRouter:
			if cfg.OpenRouter.Kunci == "" {
				continue
			}
			o, err := BaruOpenRouter(cfg.OpenRouter.Kunci.Nilai(), cfg.OpenRouter.Model)
			if err != nil {
				return nil, err
			}
			daftar = append(daftar, o)
		}
	}
	if len(daftar) == 0 {
		return nil, ErrTidakAdaPenyedia
	}
	return BaruRantai(daftar, OpsiRantai{Log: log, BatasHarian: cfg.BatasHarian})
}
