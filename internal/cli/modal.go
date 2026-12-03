package cli

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// modalBox — содержимое модального окна: заголовок, строки и позиция
// курсора внутри них. Курсор всегда указывает на одну из строк содержимого
// (не считая рамки), поэтому рамку можно рисовать сколь угодно толстой,
// не пересчитывая раскладку.
type modalBox struct {
	title   string
	rows    []string
	cursorX int
	cursorY int
}

// modalBorder — ширина рамки окна в колонках терминала: "│ " слева и " │"
// справа.
const modalBorder = 4

// maxModalContent keeps a wide terminal from turning every dialog into a full-
// width wall of text: menus read better in a column.
const maxModalContent = 88

// frameBoxLines оборачивает содержимое рамкой и подгоняет по ширине
// терминала. Возвращает готовые строки и координаты курсора внутри рамки.
func frameBoxLines(box modalBox, width int) ([]string, int, int) {
	// content — ширина текста между вертикальными сторонами рамки; frame —
	// полная ширина окна. Все строки рамки обязаны быть ширины frame: если
	// стороны будут уже заголовка, окно «поедет» и вылезет за терминал.
	content := displayWidth(box.title) + 2
	for _, r := range box.rows {
		if w := displayWidth(r); w > content {
			content = w
		}
	}
	if avail := width - modalBorder; avail > 0 && content > avail {
		content = avail
	}
	if content > maxModalContent {
		content = maxModalContent
	}
	if content < 8 {
		content = 8
	}
	frame := content + modalBorder

	lines := make([]string, 0, len(box.rows)+2)
	// Заголовок может оказаться шире окна (например, полный путь в окне
	// выбора папки). Обрезаем его сам, иначе верхняя сторона вылезет за
	// терминал и разъедет кадр по колонкам.
	label := fitWidth(box.title, max(0, frame-8))
	fill := max(0, frame-5-displayWidth(label))
	top := colorRule + "╭─ " + colorReset + colorAccent + colorBold + label + colorReset +
		colorRule + " " + strings.Repeat("─", fill) + "╮" + colorReset
	lines = append(lines, top)
	for i, row := range box.rows {
		padded := fitWidth(row, content)
		if w := displayWidth(padded); w < content {
			padded += strings.Repeat(" ", content-w)
		}
		marker := " "
		if i == box.cursorY {
			marker = colorAccent + "▌" + colorReset
		}
		lines = append(lines, colorRule+"│"+colorReset+marker+padded+" "+colorRule+"│"+colorReset)
	}
	lines = append(lines, colorRule+"╰"+strings.Repeat("─", max(0, frame-2))+"╯"+colorReset)

	// Курсор стоит на выбранной строке содержимого: левая граница рамки и
	// маркер занимают ровно две колонки.
	return lines, 2 + box.cursorX, 1 + box.cursorY
}

// modalOrigin — левый верхний угол окна в кадре: по центру, но не выходя за
// терминал. Отрисовка и попадание клика считают его одинаково, иначе клик по
// строке вёл бы в соседнее окно.
func modalOrigin(boxW, boxH, width, height int) (x, y int) {
	if width <= 0 || height <= 0 {
		return 0, 0
	}
	x = max(0, (width-boxW)/2)
	if x+boxW > width {
		x = max(0, width-boxW)
	}
	y = max(0, (height-boxH)/2)
	return x, y
}

// overlayModal размещает окно по центру кадра. Возвращает новый кадр и
// позицию курсора в его координатах.
func overlayModal(frame []string, box modalBox, width, height int) ([]string, int, int) {
	if height <= 0 || len(frame) == 0 {
		return frame, 0, 0
	}
	lines, cursorX, cursorY := frameBoxLines(box, width)
	boxW := displayWidth(lines[0])
	boxH := len(lines)

	originX, originY := modalOrigin(boxW, boxH, width, height)

	out := make([]string, len(frame))
	copy(out, frame)
	for i := 0; i < boxH && originY+i < len(out); i++ {
		row := originY + i
		// Куски исходной строки по бокам окна вырезаются по колонкам,
		// а не по байтам: срез по байтам попал бы внутрь escape-последовательности
		// и оставил бы в кадре огрызок цвета.
		left := strings.Repeat(" ", originX)
		right := strings.Repeat(" ", max(0, width-originX-boxW))
		rowWidth := displayWidth(out[row])
		if originX > 0 && originX < rowWidth {
			left = ansi.Cut(out[row], 0, originX)
		}
		if cut := originX + boxW; cut < rowWidth {
			right = ansi.Cut(out[row], cut, width)
		}
		out[row] = left + lines[i] + right
	}
	return out, originX + cursorX, originY + cursorY
}
