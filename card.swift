// rss-card <ns> <id>: one unread update in a small window. The SwiftBar menu opens it.
// It quits when the update is marked as read, or on Esc, Close or a click elsewhere.
import AppKit
import SwiftUI

struct Link: Decodable {
    let label: String
    let url: URL
}

struct Item: Decodable {
    let id: Int
    let sender: String
    let text: String
    let created: TimeInterval
    let links: [Link]
}

/// Runs the rss next to this program.
func rss(_ args: String...) throws -> Data {
    let process = Process(), out = Pipe(), err = Pipe()
    process.executableURL = Bundle.main.executableURL!.resolvingSymlinksInPath()
        .deletingLastPathComponent().appendingPathComponent("rss")
    process.arguments = args
    process.standardOutput = out
    process.standardError = err
    try process.run()
    let data = out.fileHandleForReading.readDataToEndOfFile()
    let message = err.fileHandleForReading.readDataToEndOfFile()
    process.waitUntilExit()
    if process.terminationStatus != 0 {
        throw NSError(domain: "rss", code: 1, userInfo: [
            NSLocalizedDescriptionKey: String(decoding: message, as: UTF8.self)
                .trimmingCharacters(in: .whitespacesAndNewlines),
        ])
    }
    return data
}

struct Card: View {
    let ns: String
    let item: Item
    @State private var error: String?

    var text: some View {
        Text(verbatim: item.text)
            .textSelection(.enabled)
            .fixedSize(horizontal: false, vertical: true)
            .frame(maxWidth: .infinity, alignment: .leading)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            VStack(alignment: .leading, spacing: 2) {
                Text(verbatim: item.sender.isEmpty ? ns : item.sender).font(.headline)
                Text("\(ns), \(Date(timeIntervalSince1970: item.created).formatted(date: .abbreviated, time: .shortened))")
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
            }
            ViewThatFits(in: .vertical) {
                text
                ScrollView { text }
            }
            .frame(maxHeight: 360)
            ForEach(item.links, id: \.url) { link in
                // The card stays open, to mark the update as read after a look.
                Button { NSWorkspace.shared.open(link.url) } label: {
                    Label(link.label, systemImage: "arrow.up.right").lineLimit(1)
                }
                .controlSize(.large)
                .help(link.url.absoluteString)
            }
            if let error {
                Text(verbatim: error).font(.callout).foregroundStyle(.red)
            }
            HStack {
                Spacer()
                Button("Close") { exit(0) }
                    .keyboardShortcut(.cancelAction)
                Button("Mark as Read") {
                    do {
                        _ = try rss("read", ns, String(item.id))
                        exit(0)
                    } catch { self.error = error.localizedDescription }
                }
                .buttonStyle(.borderedProminent)
                .keyboardShortcut(.defaultAction)
            }
            .controlSize(.large)
        }
        .padding(20)
        .frame(width: 380)
        .background(.regularMaterial)
    }
}

let args = CommandLine.arguments
guard args.count == 3, let id = Int(args[2]) else {
    FileHandle.standardError.write(Data("usage: rss-card <ns> <id>\n".utf8))
    exit(2)
}
let ns = args[1]
let item: Item
do {
    let unread = try JSONDecoder().decode([Item].self, from: rss("list", ns, "--json"))
    guard let found = unread.first(where: { $0.id == id }) else { exit(0) } // read in the meantime
    item = found
} catch {
    FileHandle.standardError.write(Data("rss-card: \(error.localizedDescription)\n".utf8))
    exit(1)
}

let app = NSApplication.shared
app.setActivationPolicy(.accessory) // no Dock icon

let panel = NSPanel(
    contentRect: .zero,
    styleMask: [.titled, .fullSizeContentView, .nonactivatingPanel],
    backing: .buffered, defer: false
)
let host = NSHostingView(rootView: Card(ns: ns, item: item))
host.safeAreaRegions = [] // no room for the hidden title bar
panel.contentView = host
panel.setContentSize(host.fittingSize)
panel.title = "rss"
panel.titleVisibility = .hidden
panel.titlebarAppearsTransparent = true
panel.isOpaque = false
panel.backgroundColor = .clear
panel.level = .popUpMenu
panel.hidesOnDeactivate = false
panel.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary]

// Under the menu bar, where the menu was clicked.
let mouse = NSEvent.mouseLocation
if let area = (NSScreen.screens.first { NSMouseInRect(mouse, $0.frame, false) } ?? NSScreen.main)?.visibleFrame {
    let size = panel.frame.size
    let x = min(max(mouse.x - size.width / 2, area.minX + 8), area.maxX - size.width - 8)
    panel.setFrameOrigin(NSPoint(x: x, y: area.maxY - size.height - 8))
}
panel.makeKeyAndOrderFront(nil)
let outside = NSEvent.addGlobalMonitorForEvents(matching: [.leftMouseDown, .rightMouseDown]) { _ in exit(0) }
app.run()
