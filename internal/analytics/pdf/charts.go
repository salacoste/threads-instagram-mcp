package pdf

import (
	"fmt"

	"github.com/go-pdf/fpdf"

	"github.com/salacoste/threads-instagram-mcp/internal/analytics"
)

func drawDemographicsSection(doc *fpdf.Fpdf, accounts []analytics.MediaKitAccountSummary, accent rgb, marginX, usableW float64) {
	hasAny := false
	for _, a := range accounts {
		if a.Demographics != nil {
			hasAny = true
			break
		}
	}
	if !hasAny {
		return
	}

	drawSectionTitle(doc, "Audience Demographics", accent, marginX, usableW)

	for _, a := range accounts {
		if a.Demographics == nil {
			continue
		}
		if doc.GetY() > 240 {
			doc.AddPage()
		}

		doc.SetFont(fontFamily, "B", 9.5)
		doc.SetTextColor(30, 41, 59)
		doc.SetX(marginX)
		doc.CellFormat(usableW, 5.5, SanitizePDFText(fmt.Sprintf("@%s (%s)", a.Username, a.Platform), 64), "", 1, "L", false, 0, "")

		d := a.Demographics
		if d.PrivacyFloorNote != "" {
			doc.SetFont(fontFamily, "", 8.5)
			doc.SetTextColor(100, 116, 139)
			doc.SetX(marginX)
			doc.MultiCell(usableW, 4.5, SanitizePDFText(d.PrivacyFloorNote, 180), "", "L", false)
			doc.Ln(2)
		}

		groups := []struct {
			title   string
			buckets []analytics.DemographicBucket
		}{
			{"Age", d.Age},
			{"Gender", d.Gender},
			{"Top Countries", d.Country},
			{"Top Cities", d.City},
		}

		colW := (usableW - 6) / 2
		colIdx := 0
		rowStartY := doc.GetY()
		maxRowY := rowStartY

		for _, g := range groups {
			if len(g.buckets) == 0 {
				continue
			}
			x := marginX
			if colIdx%2 == 1 {
				x = marginX + colW + 6
			} else {
				rowStartY = doc.GetY()
				maxRowY = rowStartY
			}
			endY := drawBarGroup(doc, g.title, g.buckets, accent, x, rowStartY, colW)
			if endY > maxRowY {
				maxRowY = endY
			}
			colIdx++
			if colIdx%2 == 0 {
				doc.SetY(maxRowY + 2)
			}
		}
		if colIdx%2 == 1 {
			doc.SetY(maxRowY + 2)
		}
		doc.Ln(2)
	}
}

func drawBarGroup(doc *fpdf.Fpdf, title string, buckets []analytics.DemographicBucket, accent rgb, x, y, width float64) float64 {
	doc.SetXY(x, y)
	doc.SetFont(fontFamily, "B", 8.5)
	doc.SetTextColor(71, 85, 105)
	doc.CellFormat(width, 4.5, title, "", 1, "L", false, 0, "")
	curY := y + 5.0

	labelW := width * 0.34
	pctW := 13.0
	barW := width - labelW - pctW - 2.0
	if barW < 15 {
		barW = 15
	}

	limit := min(len(buckets), 3)
	for i := range limit {
		bk := buckets[i]
		pct := bk.SharePct
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}

		doc.SetXY(x, curY)
		doc.SetFont(fontFamily, "", 8)
		doc.SetTextColor(30, 41, 59)
		doc.CellFormat(labelW, 4.5, SanitizePDFText(bk.Key, 20), "", 0, "L", false, 0, "")

		// Background track.
		barX := x + labelW + 1
		doc.SetFillColor(226, 232, 240)
		doc.Rect(barX, curY+0.9, barW, 2.7, "F")

		// Accent fill bar.
		fillW := (barW * pct) / 100.0
		if fillW > 0 {
			doc.SetFillColor(accent.r, accent.g, accent.b)
			doc.Rect(barX, curY+0.9, fillW, 2.7, "F")
		}

		doc.SetXY(barX+barW+1, curY)
		doc.SetFont(fontFamily, "", 8)
		doc.SetTextColor(71, 85, 105)
		doc.CellFormat(pctW, 4.5, fmt.Sprintf("%.1f%%", pct), "", 0, "R", false, 0, "")
		curY += 5.0
	}
	return curY
}
