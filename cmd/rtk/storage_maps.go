//go:build !no_tgbot && !no_storage

package main

import (
	"fmt"
	"sort"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/storage"
)

// Наглядные карты для экранов накопителей: разметка диска — 10 цветных квадратов (раздел — свой цвет,
// ⬜ — неразмечено), заполненность раздела — 10 делений ▰▱ (отличается от карты разметки с первого взгляда).

const mapWidth = 10

var mapColors = []string{"🟦", "🟩", "🟨", "🟪", "🟧", "🟥", "🟫"}

const mapFree = "⬜"

// partColor — цвет раздела по порядковому номеру (0…), по кругу.
func partColor(i int) string { return mapColors[i%len(mapColors)] }

// unallocMeaningful — неразмеченное место стоит показывать: больше 16 МиБ и больше 2 % диска.
func unallocMeaningful(unalloc, disk uint64) bool {
	return unalloc > 16<<20 && unalloc*50 > disk
}

// diskMap — ровно 10 квадратов: каждый раздел с размером > 0 — хотя бы 1 (если их ≤ 10), заметное
// неразмеченное место — хотя бы 1 ⬜, остальное — пропорционально (метод наибольших остатков).
func diskMap(sizes []uint64, disk uint64) string {
	var sum uint64
	for _, s := range sizes {
		sum += s
	}
	if sum == 0 {
		return strings.Repeat(mapFree, mapWidth)
	}
	type item struct {
		sym  string
		size uint64
		n    int
		rem  float64
	}
	var items []item
	for i, s := range sizes {
		if s > 0 {
			items = append(items, item{sym: partColor(i), size: s})
		}
	}
	if disk > sum && unallocMeaningful(disk-sum, disk) {
		items = append(items, item{sym: mapFree, size: disk - sum})
	}
	total := uint64(0)
	for _, it := range items {
		total += it.size
	}
	used := 0
	for i := range items { // пропорционально, остаток — наибольшим остаткам
		exact := float64(items[i].size) / float64(total) * mapWidth
		items[i].n = int(exact)
		items[i].rem = exact - float64(items[i].n)
		used += items[i].n
	}
	order := make([]int, len(items))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return items[order[a]].rem > items[order[b]].rem })
	for k := 0; k < mapWidth-used; k++ {
		items[order[k%len(order)]].n++
	}
	if len(items) <= mapWidth { // маленький раздел не пропадает: 1 квадрат за счёт самого большого
		for i := range items {
			for items[i].n == 0 {
				big := 0
				for j := range items {
					if items[j].n > items[big].n {
						big = j
					}
				}
				items[big].n--
				items[i].n++
			}
		}
	}
	var b strings.Builder
	for _, it := range items {
		b.WriteString(strings.Repeat(it.sym, it.n))
	}
	return b.String()
}

// fillBar — «▰▰▰▰▰▰▰▰▱▱ 82%»: 0…100 %, 0…10 делений; от 5 % — хотя бы одно деление.
func fillBar(used, total uint64) string {
	pct := 0
	if total > 0 {
		if used > total {
			used = total
		}
		pct = int(used * 100 / total)
	}
	n := (pct + 5) / 10
	if n == 0 && pct >= 5 {
		n = 1
	}
	if n > mapWidth {
		n = mapWidth
	}
	return strings.Repeat("▰", n) + strings.Repeat("▱", mapWidth-n) + fmt.Sprintf(" %d%%", pct)
}

// partUsage — занято/всего раздела (смонтированного или активного swap); ok=false — неизвестно.
func partUsage(p storage.PartView) (used, total uint64, ok bool) {
	switch {
	case p.Mounted() && p.Mount.Total > 0:
		return p.Mount.Total - p.Mount.Free, p.Mount.Total, true
	case p.Swap && p.SwapTotal > 0:
		return p.SwapUsed, p.SwapTotal, true
	}
	return 0, 0, false
}

func diskSizes(d storage.DiskView) []uint64 {
	s := make([]uint64, len(d.Parts))
	for i, p := range d.Parts {
		s[i] = p.Size
	}
	return s
}

// diskUnalloc — неразмеченное место диска, если его стоит показывать.
func diskUnalloc(d storage.DiskView) uint64 {
	var sum uint64
	for _, p := range d.Parts {
		sum += p.Size
	}
	if len(d.Parts) == 0 || sum == 0 {
		return d.Size
	}
	if d.Size > sum && unallocMeaningful(d.Size-sum, d.Size) {
		return d.Size - sum
	}
	return 0
}
