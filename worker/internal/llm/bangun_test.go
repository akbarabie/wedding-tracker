package llm

import (
	"errors"
	"strings"
	"testing"

	"github.com/akbarabie/wedding-tracker/worker/internal/konfigurasi"
)

func cfgLengkap() konfigurasi.LLM {
	return konfigurasi.LLM{
		Urutan: []string{"gemini", "groq", "openrouter"},
		Gemini: konfigurasi.PengaturanGemini{
			Kunci: "AIzaSyUJI0123456789abcdefghij", Model: []string{"gemini-a", "gemini-b"},
		},
		Groq:        konfigurasi.PengaturanKompatibel{Kunci: "gsk_uji0123456789abcdefghij", Model: "qwen/qwen3.8-27b"},
		OpenRouter:  konfigurasi.PengaturanKompatibel{Kunci: "sk-or-v1-uji0123456789abc", Model: "openrouter/free"},
		BatasHarian: map[string]int{"gemini/gemini-a": 20},
	}
}

func TestBangunRantaiUrutanDanModelBanyak(t *testing.T) {
	r, err := BangunRantai(cfgLengkap(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "gemini/gemini-a,gemini/gemini-b,groq/qwen/qwen3.8-27b,openrouter/openrouter/free"
	if got := strings.Join(r.Kunci(), ","); got != want {
		t.Errorf("urutan rantai salah:\n dapat   %s\n seharusnya %s", got, want)
	}
	if r.entri[0].batasHarian != 20 || r.entri[1].batasHarian != 0 {
		t.Errorf("jatah harian harus terpasang hanya pada entri yang disebut: %d %d", r.entri[0].batasHarian, r.entri[1].batasHarian)
	}
}

func TestBangunRantaiMengikutiUrutanKustom(t *testing.T) {
	c := cfgLengkap()
	c.Urutan = []string{"openrouter", "groq"}
	r, err := BangunRantai(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.Kunci(), ","); got != "openrouter/openrouter/free,groq/qwen/qwen3.8-27b" {
		t.Errorf("urutan kustom salah, dan gemini yang tidak disebut harus tidak ikut: %s", got)
	}
}

func TestBangunRantaiMelewatiPenyediaTanpaKunci(t *testing.T) {
	c := cfgLengkap()
	c.Gemini.Kunci = ""
	c.OpenRouter.Kunci = ""
	r, err := BangunRantai(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.Kunci(), ","); got != "groq/qwen/qwen3.8-27b" {
		t.Errorf("hanya penyedia berkunci yang boleh masuk: %s", got)
	}
}

func TestBangunRantaiTanpaKunciSamaSekali(t *testing.T) {
	c := cfgLengkap()
	c.Gemini.Kunci, c.Groq.Kunci, c.OpenRouter.Kunci = "", "", ""
	if _, err := BangunRantai(c, nil); !errors.Is(err, ErrTidakAdaPenyedia) {
		t.Errorf("seharusnya ErrTidakAdaPenyedia, dapat %v", err)
	}
}

func TestBangunRantaiModelGeminiTidakValidDitolak(t *testing.T) {
	c := cfgLengkap()
	c.Gemini.Model = []string{"model buruk"}
	if _, err := BangunRantai(c, nil); err == nil {
		t.Error("nama model yang tidak valid harus ditolak saat rantai disusun")
	}
}
