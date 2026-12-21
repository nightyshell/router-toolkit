//go:build no_remote

package main

func SetBotEditor(func(chat, msg int64, text string, buttons [][][2]string)) {}

func SetBotEditorHTML(func(chat, msg int64, text string, buttons [][][2]string)) {}
