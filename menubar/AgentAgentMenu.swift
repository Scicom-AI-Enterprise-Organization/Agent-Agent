// Agent-Agent menu bar app: a glance at every Claude Code session, and the door to the dashboard.
// It holds no state of its own: everything comes from the supervisor daemon (GET /api/state)
// and every action goes back to it (POST /op, POST /api/settings).
//
// The daemon also runs this binary as `AgentAgentMenu --notify <title> <body> [url]` to post a
// notification: sent from this bundle it carries this app's name and icon, and a click on it
// comes back here and opens the url.
import AppKit
import UniformTypeIdentifiers
import UserNotifications

final class AppDelegate: NSObject, NSApplicationDelegate, NSMenuDelegate, UNUserNotificationCenterDelegate {
    let home = FileManager.default.homeDirectoryForCurrentUser.path
    var item: NSStatusItem!
    let menu = NSMenu()
    var timer: Timer?
    var state: [String: Any]?
    var accts: [String: Any]?
    var acctsAt = Date.distantPast
    // usage next to the icon is on unless turned off in the menu (a notch leaves little room)
    var showUsage: Bool {
        get { UserDefaults.standard.object(forKey: "showUsage") as? Bool ?? true }
        set { UserDefaults.standard.set(newValue, forKey: "showUsage") }
    }

    lazy var addr: String = {
        if let env = try? String(contentsOfFile: home + "/.agent-agent/env", encoding: .utf8) {
            for line in env.split(separator: "\n") where line.hasPrefix("AA_ADDR=") {
                // listening on every interface: this app still reaches it locally
                return String(line.dropFirst("AA_ADDR=".count)).trimmingCharacters(in: .whitespaces)
                    .replacingOccurrences(of: "0.0.0.0:", with: "127.0.0.1:")
            }
        }
        return "127.0.0.1:7717"
    }()
    var base: String { "http://" + addr }

    func applicationDidFinishLaunching(_ n: Notification) {
        item = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        menu.delegate = self
        item.menu = menu
        refresh()
        timer = Timer.scheduledTimer(withTimeInterval: 8, repeats: true) { [weak self] _ in self?.refresh() }
        // macOS asks once whether Agent-Agent may show notifications
        let nc = UNUserNotificationCenter.current()
        nc.delegate = self
        nc.requestAuthorization(options: [.alert, .sound]) { _, _ in }
    }

    // MARK: notifications

    func userNotificationCenter(_ c: UNUserNotificationCenter, didReceive r: UNNotificationResponse,
                                withCompletionHandler done: @escaping () -> Void) {
        if let u = r.notification.request.content.userInfo["url"] as? String, let url = URL(string: u) {
            NSWorkspace.shared.open(url)
        }
        done()
    }
    func userNotificationCenter(_ c: UNUserNotificationCenter, willPresent n: UNNotification,
                                withCompletionHandler done: @escaping (UNNotificationPresentationOptions) -> Void) {
        done([.banner, .list, .sound])
    }

    // MARK: daemon

    func request(_ path: String, body: [String: Any]? = nil) -> [String: Any]? {
        guard let url = URL(string: base + path) else { return nil }
        var req = URLRequest(url: url, timeoutInterval: 4)
        if let body = body {
            req.httpMethod = "POST"
            req.setValue("application/json", forHTTPHeaderField: "Content-Type")
            req.httpBody = try? JSONSerialization.data(withJSONObject: body)
        }
        var out: [String: Any]?
        let sem = DispatchSemaphore(value: 0)
        URLSession.shared.dataTask(with: req) { data, _, _ in
            if let data = data { out = try? JSONSerialization.jsonObject(with: data) as? [String: Any] }
            sem.signal()
        }.resume()
        _ = sem.wait(timeout: .now() + 5)
        return out
    }

    @discardableResult
    func op(_ name: String, _ args: [String: String]) -> Bool {
        let res = request("/op", body: ["op": name, "args": args])
        let ok = res?["ok"] as? Bool ?? false
        if !ok { alert("That did not work", res?["text"] as? String ?? "The supervisor is not answering.") }
        refresh()
        return ok
    }

    func setting(_ key: String, _ value: String) {
        _ = request("/api/settings", body: [key: value])
        refresh()
    }

    var sessions: [[String: Any]] { state?["sessions"] as? [[String: Any]] ?? [] }
    var settings: [String: String] { state?["settings"] as? [String: String] ?? [:] }
    func live(_ s: [String: Any]) -> Bool { let st = s["status"] as? String ?? ""; return st != "dead" && st != "ended" }

    // MARK: icon

    func refresh() {
        DispatchQueue.global().async {
            let st = self.request("/api/state")
            // usage changes slowly and the daemon caches it: every 30 s is plenty
            var ac: [String: Any]?
            let due = Date().timeIntervalSince(self.acctsAt) > 30
            if due { ac = self.request("/api/accounts") }
            DispatchQueue.main.async {
                self.state = st
                if due { self.acctsAt = Date(); self.accts = st == nil ? nil : ac }
                self.drawIcon()
            }
        }
    }

    // MARK: usage (Claude through cswap, Codex from its own logs; both via GET /api/accounts)

    struct Window { let label: String; let pct: Int; let resets: String }
    struct Usage { let who: String; let detail: String; let windows: [Window]
        var top: Int? { windows.map(\.pct).max() } }

    var claudeUsage: Usage? {
        guard let list = (accts?["list"] as? [String: Any])?["accounts"] as? [[String: Any]],
              let on = list.first(where: { $0["active"] as? Bool == true }) else { return nil }
        let u = (on["usage"] as? [String: Any]) ?? (on["lastGoodUsage"] as? [String: Any]) ?? [:]
        var ws: [Window] = []
        for (key, label) in [("fiveHour", "5 h"), ("sevenDay", "7 days")] {
            guard let w = u[key] as? [String: Any], let p = w["pct"] as? Double else { continue }
            ws.append(Window(label: label, pct: Int(p.rounded()), resets: parseTime(w["resetsAt"] as? String).map(clock) ?? w["clock"] as? String ?? ""))
        }
        let name = (on["alias"] as? String).flatMap { $0.isEmpty ? nil : $0 } ?? (on["email"] as? String ?? "Account \(on["number"] ?? "")")
        return Usage(who: "Claude", detail: name, windows: ws)
    }

    var codexUsage: Usage? {
        guard let c = accts?["codex"] as? [String: Any] else { return nil }
        let plans = ["plus": "ChatGPT Plus", "pro": "ChatGPT Pro", "team": "ChatGPT Team", "business": "ChatGPT Business",
                     "enterprise": "ChatGPT Enterprise", "edu": "ChatGPT Edu", "free": "ChatGPT Free"]
        let plan = c["plan"] as? String ?? ""
        var detail = plans[plan] ?? plan
        if let at = parseTime(c["as_of"] as? String) { detail += (detail.isEmpty ? "" : ", ") + "as of " + clock(at) }
        let ws = (c["windows"] as? [[String: Any]] ?? []).map { w -> Window in
            let reset = w["reset"] as? Bool ?? false
            let pct = reset ? 0 : Int(((w["pct"] as? Double) ?? 0).rounded())
            return Window(label: w["label"] as? String ?? "", pct: pct,
                          resets: reset ? "reset since" : parseTime(w["resets_at"] as? String).map(clock) ?? "")
        }
        return Usage(who: "Codex", detail: detail, windows: ws)
    }

    func parseTime(_ s: String?) -> Date? {
        guard let s = s else { return nil }
        let f = ISO8601DateFormatter()
        if let d = f.date(from: s) { return d }
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return f.date(from: s)
    }
    func clock(_ d: Date) -> String {
        let f = DateFormatter()
        f.dateFormat = Calendar.current.isDateInToday(d) ? "HH:mm" : "EEE HH:mm"
        return f.string(from: d)
    }
    func usageColor(_ p: Int) -> NSColor { p >= 90 ? .systemRed : p >= 70 ? .systemOrange : .labelColor }

    // "Claude 72%  Codex 99%": the fuller of each one's windows; the menu has both
    func usageTitle() -> NSAttributedString {
        let out = NSMutableAttributedString()
        let font = NSFont.monospacedDigitSystemFont(ofSize: 12, weight: .regular)
        for u in [claudeUsage, codexUsage].compactMap({ $0 }) {
            guard let top = u.top else { continue }
            out.append(NSAttributedString(string: "  \(u.who) ", attributes: [.font: font, .foregroundColor: NSColor.secondaryLabelColor]))
            out.append(NSAttributedString(string: "\(top)%", attributes: [.font: font, .foregroundColor: usageColor(top)]))
        }
        return out
    }

    func drawIcon() {
        guard let button = item.button else { return }
        let liveS = sessions.filter(live)
        let working = liveS.filter { ($0["status"] as? String) == "busy" }.count
        let needsYou = liveS.filter { s in
            (s["status"] as? String) == "waiting" || ((s["last_goal"] as? [String: Any])?["status"] as? String) == "blocked"
        }.count
        let name = state == nil ? "bolt.horizontal.circle" : "point.3.filled.connected.trianglepath.dotted"
        let img = NSImage(systemSymbolName: name, accessibilityDescription: "Agent-Agent")
        if working > 0 || needsYou > 0, let img = img {
            let tint: NSColor = needsYou > 0 ? .systemYellow : .systemOrange
            let cfg = NSImage.SymbolConfiguration(paletteColors: [tint])
            button.image = img.withSymbolConfiguration(cfg)
        } else {
            img?.isTemplate = true
            button.image = img
        }
        button.imagePosition = .imageLeft
        let count = state == nil ? " !" : (liveS.isEmpty ? "" : " \(working)/\(liveS.count)")
        let t = NSMutableAttributedString(string: count, attributes: [.font: NSFont.menuBarFont(ofSize: 0)])
        if state != nil && showUsage { t.append(usageTitle()) }
        button.attributedTitle = t
        var tip = state == nil ? "Agent-Agent: the supervisor is not answering"
            : "Agent-Agent: \(working) working, \(liveS.count) live" + (needsYou > 0 ? ", \(needsYou) need you" : "")
        for u in [claudeUsage, codexUsage].compactMap({ $0 }) where !u.windows.isEmpty {
            tip += "\n\(u.who): " + u.windows.map { "\($0.label) \($0.pct)%" }.joined(separator: " · ")
        }
        button.toolTip = tip
    }

    // MARK: menu

    func menuNeedsUpdate(_ m: NSMenu) {
        state = request("/api/state") ?? state
        drawIcon()
        m.removeAllItems()
        add(m, "Open dashboard", #selector(openDashboard), key: "d")
        m.addItem(.separator())
        guard state != nil else {
            m.addItem(disabled("The supervisor is not answering"))
            m.addItem(disabled("Start it: agent-agent install"))
            m.addItem(.separator())
            add(m, "Open log", #selector(openLog))
            add(m, "Quit", #selector(quit), key: "q")
            return
        }
        let usages = [claudeUsage, codexUsage].compactMap { $0 }
        for u in usages { usageRows(m, u) }
        if !usages.isEmpty { m.addItem(.separator()) }
        let all = sessions
        let liveS = all.filter(live), gone = all.filter { !live($0) }
        if liveS.isEmpty { m.addItem(disabled("No Claude Code sessions running")) }
        for s in liveS { m.addItem(row(s)) }
        if !gone.isEmpty {
            let sub = NSMenuItem(title: "Exited (\(gone.count))", action: nil, keyEquivalent: "")
            sub.submenu = NSMenu()
            for s in gone.prefix(15) { sub.submenu!.addItem(row(s)) }
            m.addItem(sub)
        }
        m.addItem(.separator())
        add(m, "Set all goals…", #selector(setAllGoals))
        add(m, "Message all sessions…", #selector(messageAll))
        let set = NSMenuItem(title: "Settings", action: nil, keyEquivalent: "")
        set.submenu = settingsMenu()
        m.addItem(set)
        add(m, "Open log", #selector(openLog))
        m.addItem(.separator())
        add(m, "Quit", #selector(quit), key: "q")
    }

    // Claude · husein@…            then one line per window: 5 h  42%   resets 20:30
    func usageRows(_ m: NSMenu, _ u: Usage) {
        let head = NSMenuItem(title: "", action: #selector(openDashboard), keyEquivalent: "")
        head.target = self
        let h = NSMutableAttributedString(string: u.who, attributes: [.font: NSFont.boldSystemFont(ofSize: 13)])
        if !u.detail.isEmpty {
            h.append(NSAttributedString(string: "  " + u.detail, attributes: [.font: NSFont.systemFont(ofSize: 12), .foregroundColor: NSColor.secondaryLabelColor]))
        }
        head.attributedTitle = h
        head.toolTip = "Open the dashboard"
        m.addItem(head)
        if u.windows.isEmpty { m.addItem(disabled("    no usage read yet")); return }
        let mono = NSFont.monospacedSystemFont(ofSize: 11.5, weight: .regular)
        for w in u.windows {
            let it = NSMenuItem(title: "", action: nil, keyEquivalent: "")
            let bar = 10, fill = min(bar, Int((Double(w.pct) / 10).rounded()))
            let t = NSMutableAttributedString(string: "    " + w.label.padding(toLength: 7, withPad: " ", startingAt: 0), attributes: [.font: mono, .foregroundColor: NSColor.secondaryLabelColor])
            let ink: NSColor = w.pct >= 90 ? .systemRed : w.pct >= 70 ? .systemOrange : .systemGreen
            t.append(NSAttributedString(string: String(repeating: "▮", count: fill), attributes: [.font: mono, .foregroundColor: ink]))
            t.append(NSAttributedString(string: String(repeating: "▯", count: bar - fill), attributes: [.font: mono, .foregroundColor: NSColor.tertiaryLabelColor]))
            t.append(NSAttributedString(string: String(format: " %3d%%", w.pct), attributes: [.font: mono, .foregroundColor: NSColor.labelColor]))
            if !w.resets.isEmpty {
                t.append(NSAttributedString(string: w.resets == "reset since" ? "   reset since" : "   resets " + w.resets, attributes: [.font: NSFont.systemFont(ofSize: 11.5), .foregroundColor: NSColor.secondaryLabelColor]))
            }
            it.attributedTitle = t
            m.addItem(it)
        }
    }

    func row(_ s: [String: Any]) -> NSMenuItem {
        let status = s["status"] as? String ?? ""
        let goal = s["goal"] as? [String: Any]
        let lastGoal = s["last_goal"] as? [String: Any]
        let blocked = goal == nil && (lastGoal?["status"] as? String) == "blocked"
        let paused = goal == nil && (lastGoal?["status"] as? String) == "paused"
        let dot = ["busy": "🟢", "idle": "🔵", "waiting": "🟠", "restoring": "🟣"][status] ?? "⚪️"
        var title = "\(blocked ? "🟠" : dot) \(s["name"] as? String ?? "?")"
        if status == "waiting" { title += "  · needs permission" }
        else if blocked { title += "  · waiting on you" }
        else if paused { title += "  · goal paused" }
        else if let g = goal {
            let waiting = !(g["recheck_at"] is NSNull) && g["recheck_at"] != nil
            title += waiting ? "  · waiting on a job" : "  · goal \(g["nudges"] as? Int ?? 0)/\(g["max_nudges"] as? Int ?? 0)"
        }
        if let n = s["unread"] as? Int, n > 0 { title += "  · \(n) unread" }
        let it = NSMenuItem(title: title, action: nil, keyEquivalent: "")
        let sub = NSMenu()
        let id = s["id"] as? String ?? ""
        if let g = goal ?? lastGoal, let text = g["text"] as? String {
            sub.addItem(disabled("Goal (\(g["status"] as? String ?? "")): " + String(text.prefix(70)) + (text.count > 70 ? "…" : "")))
        }
        sub.addItem(disabled(tilde(s["cwd"] as? String ?? "")))
        sub.addItem(.separator())
        add(sub, "Open in dashboard", #selector(openSession(_:)), rep: id)
        add(sub, "Send a message…", #selector(sendTo(_:)), rep: s)
        add(sub, goal == nil ? "Set a goal…" : "Change the goal…", #selector(setGoal(_:)), rep: s)
        if paused { add(sub, "Resume the goal", #selector(goalResume(_:)), rep: id) }
        if goal != nil { add(sub, "Pause the goal", #selector(goalPause(_:)), rep: id) }
        if goal != nil || paused {
            add(sub, "Mark goal done", #selector(goalDone(_:)), rep: id)
            add(sub, "Drop the goal", #selector(goalCancel(_:)), rep: id)
        }
        sub.addItem(.separator())
        if live(s) { add(sub, "Nudge it now", #selector(wake(_:)), rep: id) }
        else { add(sub, "Reopen the session", #selector(reopen(_:)), rep: id) }
        add(sub, "Copy session ID", #selector(copyText(_:)), rep: id)
        let mode = s["mode"] as? String ?? ""
        let cmd = "cd \"\(s["cwd"] as? String ?? "")\" && claude --resume \(id)" + (mode.isEmpty || mode == "default" ? "" : " --permission-mode \(mode)")
        add(sub, "Copy resume command", #selector(copyText(_:)), rep: cmd)
        it.submenu = sub
        return it
    }

    func settingsMenu() -> NSMenu {
        let m = NSMenu(), s = settings
        check(m, "Ask a model whether a goal is done", s["AA_JUDGE"] != "none", #selector(toggle(_:)), ["AA_JUDGE", s["AA_JUDGE"] != "none" ? "none" : "claude"])
        check(m, "Reopen sessions after a restart", s["AA_RESTORE"] != "0", #selector(toggle(_:)), ["AA_RESTORE", s["AA_RESTORE"] != "0" ? "0" : "1"])
        check(m, "Resume after a network error", s["AA_AUTO_RESUME"] != "0", #selector(toggle(_:)), ["AA_AUTO_RESUME", s["AA_AUTO_RESUME"] != "0" ? "0" : "1"])
        m.addItem(.separator())
        m.addItem(disabled("Reopen sessions in"))
        check(m, "VS Code", s["AA_TARGET"] != "terminal", #selector(toggle(_:)), ["AA_TARGET", "vscode"])
        check(m, "Terminal", s["AA_TARGET"] == "terminal", #selector(toggle(_:)), ["AA_TARGET", "terminal"])
        m.addItem(.separator())
        let ws = s["AA_VSCODE_WORKSPACE"] ?? ""
        m.addItem(disabled("Workspace: " + (ws.isEmpty ? "none" : (ws as NSString).lastPathComponent)))
        add(m, "Choose workspace…", #selector(chooseWorkspace))
        if !ws.isEmpty { add(m, "Clear workspace", #selector(toggle(_:)), rep: ["AA_VSCODE_WORKSPACE", ""]) }
        m.addItem(.separator())
        check(m, "Show usage in the menu bar", showUsage, #selector(toggleUsage), [])
        add(m, "All settings…", #selector(openSettings))
        return m
    }

    // MARK: actions

    @objc func openDashboard() { open("/") }
    @objc func openSettings() { open("/settings.html") }
    @objc func setAllGoals() { open("/index.html#set-goals") }
    @objc func openSession(_ i: NSMenuItem) { open("/session.html?id=" + (i.representedObject as? String ?? "")) }
    func open(_ path: String) { if let u = URL(string: base + path) { NSWorkspace.shared.open(u) } }
    @objc func openLog() { NSWorkspace.shared.open(URL(fileURLWithPath: home + "/.agent-agent/daemon.log")) }
    @objc func quit() { NSApp.terminate(nil) }
    @objc func toggleUsage() { showUsage.toggle(); drawIcon() }
    @objc func copyText(_ i: NSMenuItem) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(i.representedObject as? String ?? "", forType: .string)
    }
    @objc func toggle(_ i: NSMenuItem) {
        guard let kv = i.representedObject as? [String], kv.count == 2 else { return }
        setting(kv[0], kv[1])
    }
    @objc func wake(_ i: NSMenuItem) { op("wake", ["to": i.representedObject as? String ?? ""]) }
    @objc func reopen(_ i: NSMenuItem) { op("resume", ["session": i.representedObject as? String ?? ""]) }
    @objc func goalDone(_ i: NSMenuItem) { op("goal_done", ["session": i.representedObject as? String ?? "", "evidence": "marked done from the menu bar"]) }
    @objc func goalPause(_ i: NSMenuItem) { op("goal_pause", ["session": i.representedObject as? String ?? "", "reason": "from the menu bar"]) }
    @objc func goalResume(_ i: NSMenuItem) { op("goal_resume", ["session": i.representedObject as? String ?? "", "reason": "from the menu bar"]) }
    @objc func goalCancel(_ i: NSMenuItem) { op("goal_cancel", ["session": i.representedObject as? String ?? "", "reason": "dropped from the menu bar"]) }
    @objc func sendTo(_ i: NSMenuItem) {
        guard let s = i.representedObject as? [String: Any], let name = s["name"] as? String else { return }
        if let text = ask("Message for \(name)", "It reads this after its next tool call, or is woken up if idle.", "") {
            op("send", ["to": s["id"] as? String ?? name, "message": text])
        }
    }
    @objc func messageAll() {
        if let text = ask("Message for every live session", "Each session reads it after its next tool call, or is woken up if idle.", "") {
            op("send", ["to": "all", "message": text])
        }
    }
    @objc func setGoal(_ i: NSMenuItem) {
        guard let s = i.representedObject as? [String: Any], let name = s["name"] as? String else { return }
        let cur = (s["goal"] as? [String: Any])?["text"] as? String ?? ""
        if let text = ask("Goal for \(name)", "The session is kept working until this is done. Describe a finish line that can be checked.", cur) {
            op("goal_set", ["session": s["id"] as? String ?? name, "goal": text])
        }
    }
    @objc func chooseWorkspace() {
        NSApp.activate(ignoringOtherApps: true)
        let p = NSOpenPanel()
        if let t = UTType(filenameExtension: "code-workspace") { p.allowedContentTypes = [t] }
        p.message = "VS Code workspace to open before sessions are restored"
        if p.runModal() == .OK, let u = p.url { setting("AA_VSCODE_WORKSPACE", u.path) }
    }

    // MARK: helpers

    func tilde(_ p: String) -> String { p.hasPrefix(home) ? "~" + p.dropFirst(home.count) : p }
    func disabled(_ t: String) -> NSMenuItem { let i = NSMenuItem(title: t, action: nil, keyEquivalent: ""); i.isEnabled = false; return i }
    func add(_ m: NSMenu, _ t: String, _ a: Selector, key: String = "", rep: Any? = nil) {
        let i = NSMenuItem(title: t, action: a, keyEquivalent: key)
        i.target = self; i.representedObject = rep
        m.addItem(i)
    }
    func check(_ m: NSMenu, _ t: String, _ on: Bool, _ a: Selector, _ rep: [String]) {
        let i = NSMenuItem(title: t, action: a, keyEquivalent: "")
        i.target = self; i.representedObject = rep; i.state = on ? .on : .off
        m.addItem(i)
    }
    func alert(_ title: String, _ text: String) {
        NSApp.activate(ignoringOtherApps: true)
        let a = NSAlert(); a.messageText = title; a.informativeText = text; a.runModal()
    }
    func ask(_ title: String, _ info: String, _ value: String) -> String? {
        NSApp.activate(ignoringOtherApps: true)
        let a = NSAlert()
        a.messageText = title; a.informativeText = info
        a.addButton(withTitle: "OK"); a.addButton(withTitle: "Cancel")
        let scroll = NSScrollView(frame: NSRect(x: 0, y: 0, width: 380, height: 96))
        scroll.hasVerticalScroller = true; scroll.borderType = .bezelBorder
        let tv = NSTextView(frame: scroll.bounds)
        tv.isRichText = false; tv.font = .systemFont(ofSize: 13); tv.string = value
        tv.autoresizingMask = [.width]
        scroll.documentView = tv
        a.accessoryView = scroll
        a.window.initialFirstResponder = tv
        guard a.runModal() == .alertFirstButtonReturn else { return nil }
        let t = tv.string.trimmingCharacters(in: .whitespacesAndNewlines)
        return t.isEmpty ? nil : t
    }
}

// --notify <title> <body> [url]: post one notification and leave. Exit 3 means macOS has not
// (yet) been told this app may notify; the daemon then falls back to a plain notification.
if let i = CommandLine.arguments.firstIndex(of: "--notify") {
    let a = Array(CommandLine.arguments[(i + 1)...])
    let nc = UNUserNotificationCenter.current()
    nc.getNotificationSettings { s in
        guard s.authorizationStatus == .authorized || s.authorizationStatus == .provisional else { exit(3) }
        let c = UNMutableNotificationContent()
        c.title = a.count > 0 ? a[0] : "Agent-Agent"
        c.body = a.count > 1 ? a[1] : ""
        if a.count > 2 { c.userInfo = ["url": a[2]] }
        c.sound = .default
        nc.add(UNNotificationRequest(identifier: UUID().uuidString, content: c, trigger: nil)) { err in exit(err == nil ? 0 : 4) }
    }
    RunLoop.main.run(until: Date().addingTimeInterval(8))
    exit(5)
}

let app = NSApplication.shared
let delegate = AppDelegate()
app.delegate = delegate
app.setActivationPolicy(.accessory)
app.run()
