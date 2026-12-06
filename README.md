# DuplicateFinder

**Find the same file saved twice on your PC, and get the space back. Windows program.**
إنشاء أحمد سيد

<p align="center">
  <img src="docs/screenshot-setup.png" width="640" alt="Choose folders">
</p>
<p align="center">
  <img src="docs/screenshot-results.png" width="420" alt="Duplicate groups">
  <img src="docs/screenshot-arabic.png" width="420" alt="Arabic interface">
</p>

## What it does

- Add as many folders as you like. Shortcuts for Desktop, Downloads, Pictures, Documents, Videos and Music, a folder picker, or paste a path.
- Compares **content**, not names. Two copies with different names or in different folders are still found; two files with the same name and different content are not grouped.
- Fast on big folders: files are grouped by size first, then the first 64 KB is hashed, and only the survivors are read in full.
- Results show the photo itself (thumbnails), the size, how many copies there are and how much space the extra copies take, biggest saving first.
- Filter by type (photos, videos, audio, documents, archives), search by name or folder, and sort by saving, size, copies or name.
- One click keeps the oldest, the newest or the shortest path in every group. Or tick the copy you want to keep, file by file.
- **Move to a safe folder** puts the extra copies in a `.duplicates` folder inside the folder you scanned, writes a manifest, and offers **Undo** so everything goes back where it was.
- **Delete for good** needs a second tap, and says plainly that deleted files cannot be restored.
- **Save report** writes a CSV of every group and path.
- **Show in folder** opens Explorer with the file selected.
- English and Arabic (right-to-left). No account, no ads, nothing is uploaded. The window is your own browser talking to a small local server on `127.0.0.1`, protected by a random key for that run.

## Download and run

1. Download `DuplicateFinder.exe` from the [Releases](../../releases) page.
2. Double click it. There is nothing to install and no admin rights are needed.
3. The window opens in your browser. Close the tab when you are done; the program stops by itself after a while.

The program is a single file. Windows may warn that it is from an unknown publisher, because it is not signed with a paid certificate.

## Command line

```
DuplicateFinder.exe -scan "D:\Photos" -json report.json
DuplicateFinder.exe -scan "D:\Photos" -scan "D:\Docs" -min 1024 -ext jpg,png -recursive=false -json report.json
DuplicateFinder.exe -restore ".duplicates\manifest-20261206-103803.json"
```

- `-scan` can be repeated, or separate several paths with `;`
- `-min` ignores files smaller than that many bytes, `-ext` limits the types, `-recursive=false` skips subfolders
- `-json` writes the full report and exits without opening the window
- `-restore` puts back the files listed in a cleanup manifest

## Build

```
go build -ldflags "-s -w" -o DuplicateFinder.exe .
go test ./...
```

Go 1.21 or newer. The source has no dependencies outside the standard library.

## What was tested

- `go test ./...` passes: identical files are grouped and look-alikes are not, a file that differs only after the first 64 KB is not a duplicate, minimum size and extension filters, subfolders on and off, the safe folder is never scanned, quarantine then restore, restore never overwrites a file that came back in the meantime, delete mode, missing files reported instead of stopping, name collisions in the safe folder, the CSV report, the summary and the size formatting, and a scan that keeps going when one folder is missing.
- The same source was built and run on Linux, and the whole flow was driven through its own API on a demo folder of 13 files (photos, a PDF, a video): 5 groups found, 6 extra copies, 829 KB, the type filter, the search, keep-newest, move to the safe folder (all six files moved, manifest written), then Undo (all thirteen files back). The CSV and the key check were exercised too.
- The screenshots above were taken from that run in Chrome.
- The **.exe was not run on a real Windows machine**. The folder picker uses PowerShell, and Explorer integration is Windows-only, so those two paths are untested. Everything else is plain Go and was exercised on Linux.

---

## بالعربي

**اعثر على الملفات المكررة على جهازك واستعد المساحة. برنامج ويندوز.**
إنشاء أحمد سيد

- أضف أي عدد من المجلدات، أو اختر من اختصارات سطح المكتب والتنزيلات والصور والمستندات والفيديو والصوت.
- يقارن **المحتوى** لا الأسماء، فملفان بنفس المحتوى وباسمين مختلفين يُكتشفان، وملفان بنفس الاسم ومحتوى مختلف لا يُجمعان.
- سريع: يجمع الملفات بالحجم أولا، ثم يقارن أول 64 كيلوبايت، ثم يقرأ الملف كاملا فقط عند اللزوم.
- النتائج تعرض صورة الملف نفسه، والحجم، وعدد النسخ، والمساحة التي يمكن توفيرها، الأكبر أولا.
- تصفية بالنوع (صور، فيديو، صوت، مستندات، أرشيف) وبحث بالاسم أو المجلد، وترتيب.
- زر واحد يبقي الأقدم أو الأحدث أو أقصر مسار في كل مجموعة، أو اختر النسخة التي تريد إبقاءها بنفسك.
- **انقل إلى مجلد آمن**: يُنقل الزائد إلى مجلد `.duplicates` داخل المجلد الذي فحصته مع ملف سجل، ويمكن **التراجع** فيعود كل شيء مكانه.
- **احذف نهائيا** يحتاج ضغطتين، ويقول بصراحة إن المحذوف لا يعود.
- **حفظ التقرير** يكتب ملف CSV بكل المجموعات والمسارات.
- عربي وإنجليزي، بدون حساب وبدون إعلانات، ولا يُرفع أي ملف إلى الإنترنت.

**التشغيل:** نزّل `DuplicateFinder.exe` من صفحة Releases واضغط عليه مرتين. لا يحتاج تثبيتا ولا صلاحيات مدير.

**الاختبار:** اختبارات Go تمر (تجميع المتطابق، تجاهل المختلف في آخر الملف، الفلاتر، المجلدات الفرعية، النقل والتراجع، الحذف، تقرير CSV). والبرنامج نفسه جُرّب كاملا على لينكس بمجلد تجريبي فيه 13 ملفا. ملف exe لم يُجرَّب على ويندوز حقيقي، فاختيار المجلد وفتح المستكشف لم يُختبرا على جهاز ويندوز.

## License

MIT
