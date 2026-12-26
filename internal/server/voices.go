package server

import (
	"os"
	"path/filepath"
	"strings"

	"dkst/room/internal/store"
)

// Called only after the new model has generated Korean speech successfully.
// The DB marker guards assignments if a filesystem cleanup needs to be retried.
func (s *Server) retirePhonon() error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		"create table if not exists speech_migrations (engine text primary key)",
		"update users set voice='' where coalesce(voice,'') not in ('','ko','ko-f') and not exists(select 1 from speech_migrations where engine='pokka')",
		"insert or ignore into speech_migrations values('pokka')",
	} {
		if _, err = tx.Exec(q); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	old := filepath.Join(s.Dir, "tts")
	fi, err := os.Lstat(old)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return nil
	}
	return cleanupLegacyTTS(old, "")
}

// Visit only the old engine's known folders. Do not follow symbolic links or
// remove user files that happen to be alongside legacy assets.
func cleanupLegacyTTS(dir, folder string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(dir, name)
		rel := name
		if folder != "" {
			rel = folder + "/" + name
		}
		if entry.IsDir() {
			switch rel {
			case "model", "voices", "voices/voices", "custom":
				err = cleanupLegacyTTS(path, rel)
			case "venv":
				if _, e := os.Lstat(filepath.Join(path, "pyvenv.cfg")); e == nil {
					err = os.RemoveAll(path)
				} else if !os.IsNotExist(e) {
					return e
				}
			case "model/.cache", "voices/.cache":
				err = os.RemoveAll(path)
			}
		} else if entry.Type().IsRegular() {
			switch rel {
			case "ready", "model/config.json", "model/tokenizer.json", "model/model.q8.gguf", "model/default-voice.safetensors", "voices/voices.jsonl":
				err = os.Remove(path)
			default:
				if (folder == "custom" || folder == "voices/voices") && strings.EqualFold(filepath.Ext(name), ".safetensors") {
					err = os.Remove(path)
				}
			}
		}
		if err != nil {
			return err
		}
	}
	_ = os.Remove(dir) // Best effort, only succeeds for empty directories.
	return nil
}

func (s *Server) voiceUsers(t store.Tx, id string) []store.Obj {
	return t.All("select id,name from users where voice=? and kind!='deleted' order by id", id)
}
