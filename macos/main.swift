import AppKit
import WebKit
import Foundation

@MainActor
final class App: NSObject, NSApplicationDelegate, NSWindowDelegate, WKNavigationDelegate, WKUIDelegate {
    private var window: NSWindow!
    private var web: WKWebView!
    private var worker: Process?
    private var input: Pipe?
    private var keepAlive: NSStatusItem?
    private var originPort: Int?
    private var quitting = false
    private var testFolder: URL?
    private var testResult: Int32 = 1
    private var exporting: WKDownload?
    private let testing = CommandLine.arguments.contains("--self-test")

    func applicationDidFinishLaunching(_ notification: Notification) {
        makeMenu()
        let cfg = WKWebViewConfiguration()
        if testing {cfg.websiteDataStore = .nonPersistent()}
        web = WKWebView(frame: .zero, configuration: cfg)
        web.navigationDelegate = self
        web.uiDelegate = self
        let visible = NSScreen.main?.visibleFrame ?? NSRect(x:0,y:0,width:1280,height:850)
        let frame = NSRect(x:0,y:0,width:min(1190, visible.width-32),height:min(805, visible.height-56))
        window = NSWindow(contentRect:frame,styleMask:[.titled,.closable,.resizable,.miniaturizable],backing:.buffered,defer:false)
        window.minSize = NSSize(width:680, height:520)
        window.title = "LinkFlow  汇流"
        window.isReleasedWhenClosed = false
        window.delegate = self
        window.contentView = web
        window.center()
        if !testing {showWindow()}
        if testing {
            DispatchQueue.main.asyncAfter(deadline:.now()+30) { [weak self] in
                guard let self = self, !self.quitting else {return}
                self.fail("控制台启动超时")
            }
        }
        launch()
    }

    private func makeMenu() {
        let menu = NSMenu()
        let appItem = menu.addItem(withTitle: "LinkFlow", action: nil, keyEquivalent: "")
        let commands = NSMenu()
        commands.addItem(withTitle:"显示汇流",action:#selector(showWindow),keyEquivalent:"1").target=self
        commands.addItem(withTitle:"隐藏汇流",action:#selector(NSApplication.hide(_:)),keyEquivalent:"h")
        commands.addItem(.separator())
        commands.addItem(withTitle:"退出汇流",action:#selector(NSApplication.terminate(_:)),keyEquivalent:"q")
        appItem.submenu=commands
        let edit=NSMenu(title:"编辑")
        for (name, selector, key) in [("撤销","undo:","z"),("剪切","cut:","x"),("复制","copy:","c"),("粘贴","paste:","v"),("全选","selectAll:","a")] {
            edit.addItem(withTitle:name, action:Selector(selector),keyEquivalent:key)
        }
        menu.addItem(withTitle:"编辑",action:nil,keyEquivalent:"").submenu=edit
        let panels=NSMenu(title:"窗口")
        panels.addItem(withTitle:"关闭窗口",action:#selector(NSWindow.performClose(_:)),keyEquivalent:"w")
        panels.addItem(withTitle:"最小化",action:#selector(NSWindow.performMiniaturize(_:)),keyEquivalent:"m")
        menu.addItem(withTitle:"窗口",action:nil,keyEquivalent:"").submenu=panels
        NSApp.mainMenu=menu
        if !testing {
            let icon = NSStatusBar.system.statusItem(withLength:NSStatusItem.squareLength)
            icon.button?.image=NSImage(systemSymbolName:"arrow.triangle.branch",accessibilityDescription:"LinkFlow")
            icon.button?.toolTip="LinkFlow 汇流"
            icon.menu=commands.copy() as? NSMenu
            keepAlive=icon
        }
    }
    @objc private func showWindow() {
        window?.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps:true)
    }
    func applicationShouldHandleReopen(_ sender:NSApplication,hasVisibleWindows flag:Bool)->Bool {
        showWindow()
        return true
    }
    private func fail(_ text:String) {
        if !testing {
            let alert=NSAlert()
            alert.messageText="LinkFlow"
            alert.informativeText=text
            alert.runModal()
        } else {FileHandle.standardError.write(Data((text+"\n").utf8))}
        NSApp.terminate(nil)
    }
    private func launch(){
        guard let dir=Bundle.main.executableURL?.deletingLastPathComponent() else {fail("应用路径不可用");return}
        let process=Process()
        let out=Pipe(), src=Pipe(), err=Pipe()
        var args=["-native"]
        if testing {
            let tmp=FileManager.default.temporaryDirectory.appendingPathComponent("lf-"+UUID().uuidString)
            testFolder=tmp
            args += ["-data-dir",tmp.path,"-proxy","0"]
        }
        process.executableURL=dir.appendingPathComponent("LinkFlowCore")
        process.arguments=args
        process.standardInput=src
        process.standardOutput=out
        process.standardError=err
        do {try process.run()} catch {fail("无法启动汇流核心，请检查应用签名。");return}
        worker=process
        input=src
        DispatchQueue.global().async {
            let data=out.fileHandleForReading.availableData
            let answer=String(data:data,encoding:.utf8)?.trimmingCharacters(in:.whitespacesAndNewlines) ?? ""
            var issue=""
            if answer.isEmpty {
                let details=err.fileHandleForReading.availableData
                issue=String(data:details.prefix(400),encoding:.utf8) ?? ""
            }
            let message=issue
            DispatchQueue.main.async {
                let tokens=answer.split(separator:" ",maxSplits:1)
                guard tokens.count==2,let url=URL(string:String(tokens[1])),url.scheme=="http",url.host=="127.0.0.1",let port=url.port,url.fragment?.count==43 else{
                    self.fail(message.isEmpty ? "服务未返回可用的控制台入口。" : message)
                    return
                }
                if tokens[0]=="REUSE"{self.worker=nil;self.input=nil}
                else {
                    process.terminationHandler={ _ in
                        DispatchQueue.main.async {
                            if !self.quitting {NSApp.terminate(nil)}
                        }
                    }
                }
                self.originPort=port
                self.web.load(URLRequest(url:url))
            }
        }
    }

    func webView(_ webView:WKWebView,decidePolicyFor action:WKNavigationAction,decisionHandler:@escaping (WKNavigationActionPolicy)->Void){
        guard let url=action.request.url else{decisionHandler(.cancel);return}
        if url.scheme=="http" && url.host=="127.0.0.1" && url.port==originPort {decisionHandler(.allow);return}
        if url.scheme=="blob" && action.shouldPerformDownload{decisionHandler(.download);return}
        if (url.scheme=="https" || url.scheme=="http") && action.navigationType == .linkActivated {NSWorkspace.shared.open(url)}
        decisionHandler(.cancel)
    }
    func webView(_ webView:WKWebView,navigationAction:WKNavigationAction,didBecome download:WKDownload){
        exporting=download
        download.delegate=self
    }
    func webViewDidClose(_ webView: WKWebView){NSApp.terminate(nil)}
    func webView(_ webView: WKWebView, didFinish navigation:WKNavigation!){
        if testing {probe(0)}
    }
    private func probe(_ attempt:Int){
        web.evaluateJavaScript("!!(window.document.querySelector('#overview') && S && S.Online && !S.Bridge.Enabled && S.Mode==='off')") { value,_ in
            if value as? Bool == true {
                self.testResult=0
                print("WKWebView loaded the isolated LinkFlow dashboard")
                NSApp.terminate(nil)
            } else if attempt < 60 {
                DispatchQueue.main.asyncAfter(deadline:.now()+0.25){self.probe(attempt+1)}
            } else {self.fail("无法确认本地控制台")}
        }
    }
    func applicationWillTerminate(_ notification:Notification) {
        quitting=true
        input?.fileHandleForWriting.closeFile()
        if let child=worker,child.isRunning {
            let deadline=Date().addingTimeInterval(8)
            while child.isRunning && Date()<deadline {Thread.sleep(forTimeInterval:0.05)}
            if child.isRunning {child.terminate()}
        }
        if testing {
            if let tmp=testFolder, tmp.lastPathComponent.hasPrefix("lf-") {try? FileManager.default.removeItem(at:tmp)}
            fflush(stdout)
            exit(testResult)
        }
    }
}
extension App: WKDownloadDelegate {
    func download(_ download:WKDownload,decideDestinationUsing response:URLResponse,suggestedFilename:String,completionHandler:@escaping(URL?)->Void){
        let save=NSSavePanel()
        save.nameFieldStringValue="LinkFlow-events.csv"
        save.beginSheetModal(for:window){ result in completionHandler(result == .OK ? save.url:nil) }
    }
    func downloadDidFinish(_ download:WKDownload){exporting=nil}
}
@main
struct LinkFlowDesktop {
    @MainActor static func main() {
        let delegate = App()
        let app = NSApplication.shared
        app.setActivationPolicy(CommandLine.arguments.contains("--self-test") ? .accessory:.regular)
        app.delegate = delegate
        withExtendedLifetime(delegate) { app.run() }
    }
}
