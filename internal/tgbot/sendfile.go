package tgbot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// SendDocumentFile потоково отправляет файл с диска через Telegram sendDocument (multipart/form-data через io.Pipe).
// Не загружает файл в RAM — важно для резервных копий до 50 МБ на роутерах со 128 МБ RAM.
func (b *Bot) SendDocumentFile(ctx context.Context, chat int64, path, caption string) error {
	hc := b.httpc()
	if hc == nil {
		return errors.New("нет связи с Telegram")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		defer pw.Close()
		_ = mw.WriteField("chat_id", strconv.FormatInt(chat, 10))
		if caption != "" {
			_ = mw.WriteField("caption", prepText(caption))
		}
		part, err := mw.CreateFormFile("document", filepath.Base(path))
		if err != nil {
			pw.CloseWithError(err)
			return
		}
		if _, err := io.Copy(part, f); err != nil {
			pw.CloseWithError(err)
			return
		}
		if err := mw.Close(); err != nil {
			pw.CloseWithError(err)
		}
	}()

	uctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	base := b.APIBase
	if base == "" {
		base = "https://api.telegram.org"
	}
	req, err := http.NewRequestWithContext(uctx, http.MethodPost, base+"/bot"+b.Token+"/sendDocument", pr)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	// Клиент для загрузки файла: тот же транспорт, но таймаут 10 минут (у основного клиента 70 с).
	upClient := &http.Client{Transport: hc.Transport, Timeout: 10 * time.Minute}
	resp, err := upClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var res struct {
		OK   bool   `json:"ok"`
		Desc string `json:"description"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&res); err != nil {
		return fmt.Errorf("sendDocument HTTP %d: %w", resp.StatusCode, err)
	}
	if !res.OK {
		return fmt.Errorf("sendDocument: %s", res.Desc)
	}
	return nil
}
