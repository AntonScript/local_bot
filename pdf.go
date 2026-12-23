package main

/*
#cgo LDFLAGS: -l:libcairo.so.2
#include <stdlib.h>
typedef struct _cairo cairo_t;
typedef struct _cairo_surface cairo_surface_t;
extern cairo_surface_t *cairo_pdf_surface_create(const char*,double,double);
extern cairo_t *cairo_create(cairo_surface_t*);
extern void cairo_surface_finish(cairo_surface_t*);
extern int cairo_surface_status(cairo_surface_t*);
extern void cairo_surface_destroy(cairo_surface_t*);
extern void cairo_destroy(cairo_t*);
extern void cairo_show_page(cairo_t*);
extern void cairo_move_to(cairo_t*,double,double);
extern void cairo_show_text(cairo_t*,const char*);
extern void cairo_set_font_size(cairo_t*,double);
extern void cairo_set_source_rgb(cairo_t*,double,double,double);
extern void cairo_rectangle(cairo_t*,double,double,double,double);
extern void cairo_fill(cairo_t*);
static void line(cairo_t *cr, int y, const char* text, int size, double bar) {
 cairo_set_source_rgb(cr,0.07,0.17,0.27);
 cairo_set_font_size(cr,size);cairo_move_to(cr,38,y);cairo_show_text(cr,text);
 if(bar>0){cairo_set_source_rgb(cr,0.015,0.55,0.52);cairo_rectangle(cr,38,y+5,510*bar,4);cairo_fill(cr);}
}
*/
import "C"
import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"unsafe"
)

func (b *Bot) pdf(j Job) ([]byte, error) {
	if !b.permitted(j) {
		return nil, nil
	}
	rows := b.rows(j)
	weekly := j.Kind == "weekly"
	if len(rows) == 0 && !weekly {
		return nil, nil
	}
	f, e := os.CreateTemp("", "work-*.pdf")
	if e != nil {
		return nil, e
	}
	f.Close()
	defer os.Remove(f.Name())
	p := C.CString(f.Name())
	defer C.free(unsafe.Pointer(p))
	surface := C.cairo_pdf_surface_create(p, 595, 842)
	defer C.cairo_surface_destroy(surface)
	ctx := C.cairo_create(surface)
	defer C.cairo_destroy(ctx)
	y := 20
	line := func(text string, size int, bar float64) {
		if y > 765 {
			C.cairo_show_page(ctx)
			y = 20
		}
		y += size + 12
		t := C.CString(short(text, 900/size))
		defer C.free(unsafe.Pointer(t))
		C.line(ctx, C.int(y), t, C.int(size), C.double(bar))
	}
	line("Учёт времени   /   "+strings.TrimSpace(j.From+"  "+j.To), 19, 0)
	line(fmt.Sprintf("Отчётов %d     ·     %d ч", len(rows), 8*len(rows)), 13, 0)
	if weekly {
		last := j
		last.From = shift(b.day(j.From), -7)
		last.To = shift(b.day(j.To), -7)
		old := b.rows(last)
		line(fmt.Sprintf("Прошлая неделя   ·   отчётов %d     ·     %d ч", len(old), 8*len(old)), 12, 0)
		for _, change := range changes(rows, old) {
			line(change, 11, 0)
		}
	}
	modes := []string{"ku"}
	if b.manager(j.ID) && j.Arg != "ku" {
		modes = []string{"summary", "team", "ku", "person"}
		if j.Arg == "teams" {
			modes = modes[:2]
		}
		if j.Arg == "people" {
			modes = []string{"person"}
		}
	}
	if weekly {
		modes = []string{"summary", "ku"}
	}
	for _, mode := range modes {
		for _, g := range groups(rows, mode) {
			title := strings.TrimSpace(g.Team + " " + g.Person)
			if g.KU != 0 {
				title += fmt.Sprintf("   КУ %d", g.KU)
			}
			line(fmt.Sprintf("%s   ·   %d ч", short(title, 42), g.Minutes/60), 15, 0)
			tasks := slices.Sorted(maps.Keys(g.Tasks))
			slices.SortStableFunc(tasks, func(a, c string) int { return g.Tasks[c] - g.Tasks[a] })
			for i, t := range tasks {
				if mode == "summary" && i >= 4 {
					break
				}
				n := g.Tasks[t]
				if n > 0 {
					value := clock(n)
					if mode == "ku" {
						value = clock((n+g.Reports/2)/g.Reports) + " в среднем"
					}
					line(fmt.Sprintf("%s    %s    %s", value, percent(n, g.Minutes), t), 11, float64(n)/float64(g.Minutes))
				}
			}
		}
	}
	C.cairo_surface_finish(surface)
	if C.cairo_surface_status(surface) != 0 {
		return nil, fmt.Errorf("ошибка создания PDF")
	}
	return os.ReadFile(f.Name())
}
