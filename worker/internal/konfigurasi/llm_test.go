package konfigurasi

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

const (
	kunciGemini = "AIzaSyRAHASIA0123456789abcdefghij"
	kunciGroq   = "gsk_RAHASIA0123456789abcdefghij"
	kunciOR     = "sk-or-v1-RAHASIA0123456789abcdef"
)

func muatLLMUji(env map[string]string) (LLM, error) {
	return MuatLLM(func(n string) string { return env[n] })
}

func TestLLMBawaanTanpaKunci(t *testing.T) {
	l, err := muatLLMUji(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(l.Urutan, []string{"gemini", "groq", "openrouter"}) {
		t.Errorf("urutan bawaan salah: %v", l.Urutan)
	}
	if !reflect.DeepEqual(l.Gemini.Model, []string{"gemini-3.5-flash-lite", "gemini-3.8-flash"}) ||
		l.Groq.Model != "qwen/qwen3.8-27b" || l.OpenRouter.Model != "openrouter/free" {
		t.Errorf("model bawaan salah: %v %q %q", l.Gemini.Model, l.Groq.Model, l.OpenRouter.Model)
	}
	if len(l.Aktif()) != 0 || len(l.BatasHarian) != 0 || l.Gemini.LevelBerpikir != "" {
		t.Errorf("tanpa kunci tidak ada penyedia aktif: %v", l.Aktif())
	}
}

func TestLLMBawaanTidakBisaDiubahPemanggil(t *testing.T) {
	a, _ := muatLLMUji(nil)
	a.Gemini.Model[0] = "diubah"
	b, _ := muatLLMUji(nil)
	if b.Gemini.Model[0] != "gemini-3.5-flash-lite" {
		t.Error("daftar model bawaan harus salinan baru tiap kali")
	}
}

func TestLLMSemuaPengaturanDiisi(t *testing.T) {
	l, err := muatLLMUji(map[string]string{
		"LLM_URUTAN": " Groq , gemini ", "GEMINI_API_KEY": kunciGemini, "GEMINI_MODEL": "gemini-x, gemini-y,gemini-x",
		"GEMINI_LEVEL_BERPIKIR": "LOW", "GROQ_API_KEY": kunciGroq, "GROQ_MODEL": "qwen/qwen3.8-27b",
		"OPENROUTER_API_KEY": kunciOR, "OPENROUTER_MODEL": "google/gemma-4-31b-it:free",
		"LLM_BATAS_HARIAN": "gemini/gemini-x=20, groq/qwen/qwen3.8-27b=900",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(l.Urutan, []string{"groq", "gemini"}) {
		t.Errorf("urutan harus dinormalkan ke huruf kecil dan dihormati: %v", l.Urutan)
	}
	if !reflect.DeepEqual(l.Gemini.Model, []string{"gemini-x", "gemini-y"}) {
		t.Errorf("model ganda harus dibuang duplikatnya: %v", l.Gemini.Model)
	}
	if l.Gemini.LevelBerpikir != "low" || l.OpenRouter.Model != "google/gemma-4-31b-it:free" {
		t.Errorf("pengaturan lain salah: %+v", l)
	}
	if l.BatasHarian["gemini/gemini-x"] != 20 || l.BatasHarian["groq/qwen/qwen3.8-27b"] != 900 {
		t.Errorf("batas harian salah: %v", l.BatasHarian)
	}
	// Aktif mengikuti urutan LLM_URUTAN, dan openrouter tidak ikut karena tidak ada di urutan
	if !reflect.DeepEqual(l.Aktif(), []string{"groq", "gemini"}) {
		t.Errorf("penyedia aktif salah: %v", l.Aktif())
	}
}

func TestLLMKunciTertukarTempatDitolakDenganPemilikAsli(t *testing.T) {
	kasus := []struct {
		nama, variabel, nilai, pemilik string
	}{
		{"kunci Groq di GEMINI", "GEMINI_API_KEY", kunciGroq, "Groq"},
		{"kunci OpenRouter di GEMINI", "GEMINI_API_KEY", kunciOR, "OpenRouter"},
		{"kunci Gemini di GROQ", "GROQ_API_KEY", kunciGemini, "Gemini"},
		{"kunci Gemini di OPENROUTER", "OPENROUTER_API_KEY", kunciGemini, "Gemini"},
		{"kunci Supabase di GEMINI", "GEMINI_API_KEY", "sb_secret_0123456789abcdefghijkl", "Supabase"},
		{"kunci Supabase di GROQ", "GROQ_API_KEY", "sb_publishable_0123456789abcdefgh", "Supabase"},
	}
	for _, k := range kasus {
		_, err := muatLLMUji(map[string]string{k.variabel: k.nilai})
		if err == nil || !strings.Contains(err.Error(), "milik "+k.pemilik) || !strings.Contains(err.Error(), k.variabel) {
			t.Errorf("%s: seharusnya ditolak dengan menyebut pemilik %s, dapat: %v", k.nama, k.pemilik, err)
			continue
		}
		if strings.Contains(err.Error(), k.nilai) {
			t.Errorf("%s: pesan galat membocorkan nilai kunci", k.nama)
		}
	}
}

func TestLLMKunciRusakDitolak(t *testing.T) {
	for nama, nilai := range map[string]string{
		"mengandung spasi": "AIzaSy abcdefghijklmnopqrstu",
		"terlalu pendek":   "AIzaSy123",
	} {
		if _, err := muatLLMUji(map[string]string{"GEMINI_API_KEY": nilai}); err == nil {
			t.Errorf("%s: seharusnya ditolak", nama)
		}
	}
}

func TestLLMPengaturanTidakValid(t *testing.T) {
	kasus := map[string]map[string]string{
		"urutan penyedia asing":        {"LLM_URUTAN": "gemini,claude"},
		"urutan ganda":                 {"LLM_URUTAN": "gemini,groq,gemini"},
		"urutan elemen kosong":         {"LLM_URUTAN": "gemini,,groq"},
		"model gemini berspasi":        {"GEMINI_MODEL": "gemini x"},
		"model gemini berpath":         {"GEMINI_MODEL": "../x"},
		"model gemini huruf besar":     {"GEMINI_MODEL": "Gemini-X"},
		"model gemini kosong ujung":    {"GEMINI_MODEL": "gemini-a,"},
		"terlalu banyak model":         {"GEMINI_MODEL": "a1,b1,c1,d1,e1"},
		"level berpikir asing":         {"GEMINI_LEVEL_BERPIKIR": "ultra"},
		"model groq tidak valid":       {"GROQ_MODEL": "qwen model"},
		"model openrouter tidak valid": {"OPENROUTER_MODEL": "a?b"},
		"batas tanpa angka":            {"LLM_BATAS_HARIAN": "gemini/x"},
		"batas nol":                    {"LLM_BATAS_HARIAN": "gemini/x=0"},
		"batas negatif":                {"LLM_BATAS_HARIAN": "gemini/x=-3"},
		"batas melebihi":               {"LLM_BATAS_HARIAN": "gemini/x=100001"},
		"batas penyedia asing":         {"LLM_BATAS_HARIAN": "claude/x=5"},
		"batas tanpa model":            {"LLM_BATAS_HARIAN": "gemini=5"},
	}
	for nama, env := range kasus {
		if _, err := muatLLMUji(env); err == nil {
			t.Errorf("%s: seharusnya ditolak", nama)
		}
	}
}

func TestLLMMelaporkanSemuaMasalahSekaligusDanMasukKeMuat(t *testing.T) {
	env := lengkap()
	env["LLM_URUTAN"] = "salah"
	env["GROQ_API_KEY"] = kunciGemini
	_, err := Muat(dariPeta(env))
	if err == nil || !strings.Contains(err.Error(), "LLM_URUTAN") || !strings.Contains(err.Error(), "GROQ_API_KEY") {
		t.Fatalf("Muat harus melaporkan masalah LLM bersama masalah lain: %v", err)
	}
}

func TestKunciLLMTidakBocorLewatPencetakan(t *testing.T) {
	env := lengkap()
	env["GEMINI_API_KEY"], env["GROQ_API_KEY"], env["OPENROUTER_API_KEY"] = kunciGemini, kunciGroq, kunciOR
	k, err := Muat(dariPeta(env))
	if err != nil {
		t.Fatal(err)
	}
	for _, cetak := range []string{fmt.Sprintf("%v", k), fmt.Sprintf("%+v", k), fmt.Sprintf("%#v", k)} {
		for _, kunci := range []string{kunciGemini, kunciGroq, kunciOR} {
			if strings.Contains(cetak, kunci) {
				t.Errorf("kunci penyedia AI bocor lewat pencetakan: %s", cetak)
			}
		}
	}
}
