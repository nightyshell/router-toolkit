//go:build !no_remote

package main

import "testing"

func TestAccessButtonsHaveMenu(t *testing.T) {
	for _, r := range accessButtons("x") {
		for _, b := range r {
			if b[1] == "nm:" {
				return
			}
		}
	}
	t.Fatal("под сообщением доступа нет кнопки «🏠 Меню»")
}
