package main

import (
	"strings"
	"testing"

	"github.com/HeGuanhao/HShell/internal/remote"
)

func TestTransferStrip(t *testing.T) {
	z := newStudio(t)
	_, sess := z.launch()
	z.previewData(sess)
	z.chooseLighting(true)
	z.feed(sess, []byte(exampleOutput))
	z.mx, z.my, z.notice = 0, 0, ""
	download := remote.Transfer{ID: "one", State: "running", Direction: "download", Name: "backup.tar.gz", Remote: "/home/demo/backup.tar.gz", Completed: 384 << 20, Total: 1024 << 20, BytesPerSecond: 125 << 17}
	upload := remote.Transfer{ID: "two", State: "running", Direction: "upload", Name: "release.zip", Remote: "/home/demo/release.zip", Completed: 320 << 20, Total: 512 << 20, BytesPerSecond: 8 << 20}
	z.transfer(sess.id, download)
	z.snap("download")
	z.click("transfer-strip", false)
	if !z.files.tasks {
		t.Fatal("transfer strip did not open the list")
	}
	z.click("file-tab", false)
	z.transfers = nil
	z.transfer(sess.id, upload)
	z.snap("upload")
	z.transfer(sess.id, download)
	z.prefs.Folded = true
	z.click("transfer-status", false)
	if !z.files.tasks || z.prefs.Folded {
		t.Fatal("status bar did not expand the list")
	}
	z.mx, z.my = 0, 0
	z.snap("queue")
	download.Step, download.Checked, download.CheckTotal = "校验完整文件", 256<<20, download.Total
	download.Completed = download.Total
	n, total := transferAmount(download)
	if transferPercent(n, total) != "25%" || !strings.Contains(transferEstimate(download), "MB/s") {
		t.Fatal("verification progress must be independent of acknowledged writes")
	}
	z.transfer(sess.id, download)
	z.dimensions(860, 600, 120)
	z.snap("check")
}
