// Opens every page of the window in the Mac's own web engine, off screen, and measures it. A browser with another
// engine does not show the same faults.
//
//   RAH_DATA=<folder with a state.json> Rah serve &          (a copy of real results fills the pages; RAH_PORT for both when 8872 is taken)
//   swiftc -o /tmp/rah-pages build/test/pages.swift && /tmp/rah-pages <folder for pictures> [light]
//
// room is what is left between the lowest part and the window's edge: 20, on the first page and the one with the code 0.
// wide lists parts that stick out at the sides: none.
import Cocoa
import WebKit

let measure = """
const m = document.querySelector('main:not([hidden])'); let low = 0, by = '', wide = [];
for (const e of m.querySelectorAll('*')) {
  const r = e.getBoundingClientRect(), box = e.closest('.scroll, #list');
  if (!r.width || !r.height || box && e !== box) continue;
  if (r.bottom > low) { low = r.bottom; by = e.id || e.className || e.tagName }
  if (r.right > innerWidth + .5 || r.left < -.5) wide.push(e.id || e.className);
}
return `${m.id}: room ${Math.round(innerHeight - low)} under ${by}, wide [${wide}]`
"""
func press(_ q: String) -> String { "document.querySelector('\(q)').click()" }
func row(_ words: String) -> String { "[...document.querySelectorAll('#sets .row')].find(r => r.textContent.includes('\(words)')).click()" }
// Needs an extra tunnel, or the first group open.
func group(_ words: String) -> String { "[...document.querySelectorAll('#rulelist .sbtn')].find(b => b.textContent === '\(words)')?.click()" }
// What to do, then the name of the picture to take, if any.
let steps: [(String, String?)] = [
  ("", "home"),
  (press("#tophone"), "phone"), (press("#back"), nil),
  (press("#toconfigs"), nil), ("document.querySelectorAll('#list .cf')[1]?.click()", "configs"),
  (press("#alltabs"), "tabs"), ("document.querySelectorAll('.tab')[2]?.click()", nil),
  ("[...document.querySelectorAll('#list > .acts:first-child .sbtn')].find(b => b.textContent === 'Remove')?.click()", "remove"), // it only asks
  (press("#toadd"), "add"), (press("#back"), nil), (press("#back"), nil),
  (press("#find"), "choose"), (press("#back"), nil),
  (press("#hereend"), "sees"), ("document.querySelector('#seelist .see').click(); document.querySelector('#seelist').scrollTop = 9999", "sees-end"), (press("#back"), nil),
  (press("#gear"), "settings"),
  ("[...document.querySelectorAll('#sets section')].find(s => s.textContent.startsWith('Networks')).querySelector('.row').click()", "network"), (press("#back"), nil),
  ("document.querySelector('#toupdate').click()", "update"), (press("#back"), nil),
  (row("Apps and sites"), nil), ("document.querySelector('#rulelist .cf')?.click()", "rules"),
  (group("Add apps"), "apps"), (press("#back"), nil), (group("Add sites"), "sites"), (press("#back"), nil),
  (group("Change configs"), "tunnel"), (press("#untunnel"), "untunnel"), (press("#back"), nil), (press("#back"), nil), // it only asks
  (row("DNS"), nil), ("document.querySelectorAll('#dnslist .pick')[5].click()", nil),
  ("document.querySelector('#dnsown').value = '1.2.3'; " + press("#dnssave"), "dns"),
]

let out = CommandLine.arguments[1], light = CommandLine.arguments.contains("light")
let app = NSApplication.shared
app.setActivationPolicy(.prohibited)
app.appearance = NSAppearance(named: light ? .aqua : .darkAqua)
let view = WKWebView(frame: NSRect(x: 0, y: 0, width: 400, height: 620))
let window = NSWindow(contentRect: view.frame, styleMask: [.borderless], backing: .buffered, defer: false)
window.appearance = app.appearance
window.contentView = view
view.load(URLRequest(url: URL(string: "http://127.0.0.1:\(ProcessInfo.processInfo.environment["RAH_PORT"] ?? "8872")/")!))

func ask(_ js: String, _ then: @escaping (Any?) -> Void) {
  view.callAsyncJavaScript(js, arguments: [:], in: nil, in: .page) { r in
    if case .failure(let e) = r { print("ERROR", (e as NSError).userInfo["WKJavaScriptExceptionMessage"] ?? e, "in:", js.prefix(80)) }
    then(try? r.get())
  }
}
func step(_ i: Int) {
  if i == steps.count { exit(0) }
  ask(steps[i].0) { _ in
    DispatchQueue.main.asyncAfter(deadline: .now() + 1.2) {
      guard let name = steps[i].1 else { return step(i + 1) }
      ask(measure) { said in
        print(said ?? "")
        view.takeSnapshot(with: nil) { image, _ in
          if let t = image?.tiffRepresentation, let png = NSBitmapImageRep(data: t)?.representation(using: .png, properties: [:]) {
            try? png.write(to: URL(fileURLWithPath: "\(out)/\(name).png"))
          }
          step(i + 1)
        }
      }
    }
  }
}
DispatchQueue.main.asyncAfter(deadline: .now() + 6) { step(0) } // the first look at the network
app.run()
