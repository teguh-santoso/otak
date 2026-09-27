# OTAK1 — Spesifikasi Container `data.otak`

Format file tunggal untuk penyimpanan memori agen AI.
Dibaca/ditulis oleh binary Go `otak`. Manusia tidak diharapkan membaca file ini
secara langsung; semua interaksi dilakukan lewat CLI atau MCP.

- Versi format: **major 1, minor 0**
- Byte order: **little-endian** untuk semua angka biner
- Hash: **CRC32C** (Castagnoli, `hash/crc32` IEEE poly tidak dipakai)
- Sifat: **append-only** + kompaksi atomik

---

## 1. Header (offset 0, tetap 64 byte)

| Off | Size | Field | Keterangan |
|----:|-----:|-------|------------|
| 0 | 5 | `magic` | ASCII `OTAK1` (`4F 54 41 4B 31`) |
| 5 | 1 | `version_major` | `1` |
| 6 | 1 | `version_minor` | `0` |
| 7 | 1 | `reserved0` | `0` |
| 8 | 2 | `flags` | u16, saat ini semua bit `0` |
| 10 | 6 | `reserved1` | `0` |
| 16 | 16 | `file_uuid` | UUID acak saat `otak init` |
| 32 | 8 | `created_unix` | detik Unix saat file dibuat |
| 40 | 8 | `last_compact_unix` | detik Unix kompaksi terakhir; `0` = belum pernah |
| 48 | 4 | `header_crc32c` | CRC32C atas byte `[0,48)` |
| 52 | 12 | `reserved2` | `0` |

Pembaca:
1. Baca 64 byte. `magic` atau `header_crc32c` salah → file ditolak.
2. `version_major` != 1 → ditolak (incompatible).
3. `version_minor` lebih besar dari yang dikenal → **boleh dibaca** (forward compatible).

---

## 2. Frame (mengikuti header, berulang sampai EOF)

Setiap frame:

| Off | Size | Field | Keterangan |
|----:|-----:|-------|------------|
| 0 | 4 | `payload_len` | u32, panjang payload. Maksimum **64 MiB** |
| 4 | 1 | `type` | tipe frame, lihat §3 |
| 5 | 1 | `flags` | bit0 = payload terkompresi (reserved, MVP selalu `0`) |
| 6 | 2 | `reserved` | `0` |
| 8 | 4 | `payload_crc32c` | CRC32C atas payload mentah |
| 12 | N | `payload` | `payload_len` byte |

### Aturan pemuatan (robustness)

- Frame terpotong / `payload_len` melewati EOF → **hentikan pemindaian**; byte sisa
  dianggap tail korup, dilaporkan `otak doctor` sebagai `trailing_bytes`.
- `payload_crc32c` salah → hentikan pemindaian (kasus yang sama).
- `type` tidak dikenal tetapi CRC valid → **lewati frame** (forward compatible).
- Tidak ada partial-write yang menghasilkan record rusak: record hanya dianggap
  ada bila frame-nya utuh.

---

## 3. Tipe frame

| Value | Nama | Payload |
|------:|------|---------|
| `0x01` | `REC_ADD` | UTF-8 JSON **Record** (§4) |
| `0x02` | `REC_TOMBSTONE` | UTF-8 JSON `{"id":string,"reason":string,"at":int64}` |
| `0x03` | `REC_SUPERSEDE` | UTF-8 JSON `{"old_id":string,"new_id":string,"at":int64}` |
| `0x04` | `VEC_BLOCK` | biner (§5) |
| `0x05` | `META` | UTF-8 JSON (§6); **frame terakhir menang** |
| `0x06` | `CHECKPOINT` | reserved — diabaikan pembaca MVP |
| `0x07` | `BLOB` | biner (§7) |

Semua event bersifat **append-only**: tidak ada frame yang diubah atau dihapus
di tempat. Hapus = `REC_TOMBSTONE`. Ubah = `REC_SUPERSEDE` + `REC_ADD` baru.

---

## 4. Record (payload `0x01`)

```json
{
  "id": "a3f2k9",
  "type": "fact",
  "scope": "shared",
  "title": "User memakai Go untuk proyek otak",
  "body": "Proyek otak ditulis dalam Go 1.25 dan dikompilasi menjadi satu binary statis.",
  "tags": ["golang", "otak"],
  "lang": "id",
  "created": 1790000000,
  "updated": 1790000000,
  "source": "session:2026-09-27",
  "supersedes": null
}
```

| Field | Tipe | Wajib | Batas |
|-------|------|:-----:|-------|
| `id` | string | ✓ | 1–32 char, `[a-z0-9_-]` (pendek: 6 char base32 disarankan) |
| `type` | string | ✓ | enum: `fact`, `decision`, `preferensi`, `episode`, `skill`, `asset` |
| `scope` | string | ✓ | 1–32 char, `[a-z0-9_-]` — namespace per agen (`shared`, `hermes`, `openclaw`, …) |
| `title` | string | ✓ | ≤ 80 rune, satu baris |
| `body` | string | ✓ | ≤ 400 rune (`episode` ≤ 1200 rune), ≥ 1 rune |
| `tags` | []string | – | ≤ 5 item, masing-masing ≤ 24 rune |
| `lang` | string | – | BCP-47 pendek (`id`, `en`); default `id` |
| `created` | int64 | ✓ | detik Unix |
| `updated` | int64 | – | detik Unix; default = `created` |
| `source` | string | – | ≤ 64 char (id sesi/agen asal) |
| `supersedes` | string\|null | – | id record lama yang digantikan |

Record tipe `asset` memakai field tambahan:

| Field | Tipe | Wajib | Batas |
|-------|------|:-----:|-------|
| `caption` | string | ✓ | ≤ 400 rune — **wajib**, inilah yang dibaca model text-only |
| `ocr` | string | – | ≤ 1000 rune, teks hasil OCR bila ada |
| `mime` | string | – | MIME dari blob terkait |
| `sha256` | string | – | hex 64 char — merujuk frame `BLOB` |

**Prinsip konten:** satu record = satu fakta atomer, self-contained
(tanpa pronom ambigu seperti "dia/itu/proyek tadi"), bahasa bebas sesuai penulis.

---

## 5. `VEC_BLOCK` (payload `0x04`)

```
u16  id_len          (≤ 64)
id   id_bytes        (id record)
u16  key_len         (≤ 128)
key  key_bytes       (embedding_key, contoh: "ollama/nomic-embed-text@768")
u16  dim             (1..4096)
u16  reserved        (= 0)
f32  vector[dim]     (little-endian, disarankan ter-normalisasi |v|=1)
```

Aturan:
- Satu record boleh punya beberapa `VEC_BLOCK` (beberapa model embedding).
  Scan terakhir untuk pasangan `(id, key)` menang.
- Blok untuk record yang sudah tombstone/superseded diabaikan saat load.
- Kompaksi membuang vektor milik record mati.

---

## 6. `META` (payload `0x05`)

```json
{"embedding_key": "ollama/nomic-embed-text@768", "schema": 1}
```

- `embedding_key`: kunci embedding aktif untuk file ini. Satu file = satu kunci
  aktif; mesin dengan model berbeda tetap bisa baca + pencarian kata, tetapi
  menulis vektor hanya bila kunci cocok.
- Field tambahan boleh ditambahkan di versi minor mendatang — pembaca mengabaikan
  field yang tidak dikenal.

---

## 7. `BLOB` (payload `0x07`)

```
u8   mime_code     (0=png, 1=jpeg, 2=webp, 3=gif, 4=octet-stream, 5=text/plain, 6=markdown, 7=binary-unknown)
u16  rec_id_len    (≤ 64)
id   rec_id_bytes  (record `asset` pemilik)
u32  data_len      (≤ 8 MiB)
b    sha256[32]    (hash konten)
b    data[data_len]
```

- Blob di-deduplikasi berdasarkan `sha256`: beberapa record boleh merujuk sha yang
  sama; kompaksi mempertahankan satu salinan per sha yang masih dirujuk.
- Batas ukuran data: **8 MiB per blob** (ditolak oleh store).

---

## 8. Algoritma kompaksi

1. Kumpulkan record hidup (bukan tombstone, bukan superseded) + vektor + blob unik yang dirujuk + `META` terakhir.
2. Tulis ke `<file>.tmp` di direktori yang sama: header baru
   (`file_uuid` dan `created_unix` dipertahankan, `last_compact_unix` = sekarang)
   + frame-frame di atas.
3. `fsync` file, `rename` atomik menimpa file asli, `fsync` direktori.

Hasil: record mati, vektor yatim, dan byte tail korup hilang seluruhnya.

---

## 9. Model embedding

- Kunci format: `provider/model@dim` (contoh `ollama/nomic-embed-text@768`).
- Vektor disimpan sebagai `float32`, disarankan ter-normalisasi.
- Pencarian hybrid: BM25 (inverted index di memori) ⊕ cosine, digabung
  **Reciprocal Rank Fusion** (k = 60).
- Tanpa provider embedding yang tersedia → file tetap berfungsi penuh dengan BM25 saja.

## 10. Konkurensi

- Penulis memegang `flock` eksklusif pada file `data.otak`.
- Pembaca (proses lain) memegang `flock` berbagi.
- MCP server (`otak serve`) adalah pemegang lock tunggal selama berjalan.
