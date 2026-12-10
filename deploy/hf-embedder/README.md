---
title: Second Brain AI
emoji: 🧠
colorFrom: purple
colorTo: gray
sdk: docker
app_port: 7860
pinned: false
---

# Second Brain AI

All AI for the Second Brain Telegram bot, on CPU:

| Endpoint | Model | Input | Output |
|---|---|---|---|
| `POST /embed` | BAAI/bge-m3 | `{"texts": ["..."]}` | `{"embeddings": [[...]]}` (1024-dim, normalized) |
| `POST /summarize` | Gemma 4 E2B (GGUF, llama.cpp) | `{"text": "..."}` | `{"summary": "...", "tags": ["..."]}` |
| `POST /transcribe` | Kotib/uzbek_stt_v1 (Whisper medium) | `{"audio_base64": "...", "mime_type": "audio/ogg"}` | `{"text": "..."}` |
| `POST /ocr` | Tesseract (uzb, uzb_cyrl, rus, eng) | `{"image_base64": "...", "mime_type": "image/png"}` | `{"text": "..."}` |
| `GET /health` | | | status and model names, no key needed |

All `POST` endpoints need the header `X-Api-Key` matching the Space secret `EMBED_API_KEY`.
If the Space is private, callers also send `Authorization: Bearer <HF token>`.
