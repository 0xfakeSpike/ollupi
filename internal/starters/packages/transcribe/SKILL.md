---
name: "transcribe"
short_description: 将音视频转为带说话人标记的文本
description: "Transcribe audio files to text with optional diarization and known-speaker hints. Use when a user asks to transcribe speech from audio/video, extract text from recordings, or label speakers in interviews or meetings."
---

Read upstream.md for the transcription workflow. Use scripts/transcribe_diarize.py under the directory returned by activate_skill as TRANSCRIBE_CLI. Skip Codex home setup. Before uploading audio, establish that the requested service is configured and that the user authorized sending this recording to it. Never print API keys.
