import Foundation

/// The desktop helper retains the original model, kernel and OS integration.
/// Only JSON crosses the private socket; the helper never creates an old UI.
final class DesktopBridge: @unchecked Sendable {
    private let openQueue = DispatchQueue(label: "io.github.gopurr.native.desktop.open", qos: .userInitiated)
    private let rpcQueue = DispatchQueue(label: "io.github.gopurr.native.desktop.rpc", qos: .userInitiated, attributes: .concurrent)
    private let delayQueue = DispatchQueue(label: "io.github.gopurr.native.desktop.delay", qos: .utility, attributes: .concurrent)
    private let trayQueue = DispatchQueue(label: "io.github.gopurr.native.tray", qos: .userInitiated)
    private let eventsQueue = DispatchQueue(label: "io.github.gopurr.native.events", qos: .userInitiated)
    private let recoverQueue = DispatchQueue(label: "io.github.gopurr.native.desktop.recover")
    private let lock = NSLock()
    private let home: URL
    private var handle: UInt64 = 0
    private var closed = false
    private var lastEvent: UInt64 = 0 // eventsQueue only
    private var pollInFlight = false // lock
    private var onReadyHandler: (() -> Void)? // lock

    private func session() -> (UInt64, Bool) {
        lock.lock(); defer { lock.unlock() }
        return (handle, closed)
    }

    private func targetQueue(for method: String) -> DispatchQueue {
        if method.hasPrefix("host.tray.") { return trayQueue }
        if method == "desktop.node.delay" || method == "desktop.group.delay" { return delayQueue }
        return rpcQueue
    }

    init(home: URL) { self.home = home }

    func onReady(_ handler: @escaping () -> Void) {
        lock.lock()
        onReadyHandler = handler
        let ready = !closed && handle != 0
        lock.unlock()
        if ready {
            DispatchQueue.main.async { handler() }
        }
    }

    func dispatch(_ method: String, _ params: Any?, completion: @escaping (Result<Any, Error>) -> Void) {
        // Startup uses serial openQueue so the helper opens at most once; RPCs,
        // tray actions, and delay tests then run on dedicated queues without HOL blocking.
        let target = targetQueue(for: method)
        let current = session()
        if current.1 {
            target.async { completion(.failure(BridgeError("The desktop service is closed"))) }
            return
        }
        if current.0 != 0 {
            runCall(method, params, on: target, completion: completion)
            return
        }
        openQueue.async { [self] in
            do {
                let initial = session()
                guard !initial.1 else { throw BridgeError("The desktop service is closed") }
                // Same single-flight restart as a dead poll. A direct open here
                // races with recover and starts a second helper.
                if initial.0 == 0 { _ = try recover(after: 0) }
                let ready = session()
                guard !ready.1, ready.0 != 0 else { throw BridgeError("The desktop service is closed") }
                runCall(method, params, on: target, completion: completion)
            } catch { completion(.failure(error)) }
        }
    }

    private func runCall(_ method: String, _ params: Any?, on target: DispatchQueue, completion: @escaping (Result<Any, Error>) -> Void) {
        target.async { [self] in
            let current = session()
            guard !current.1, current.0 != 0 else {
                completion(.failure(BridgeError("The desktop service is closed")))
                return
            }
            do { completion(.success(try call(current.0, method, params))) }
            catch { completion(.failure(error)) }
        }
    }

    func poll(completion: @escaping (Result<[[String: Any]], Error>) -> Void) {
        lock.lock()
        guard !closed, !pollInFlight else { lock.unlock(); return }
        let currentHandle = handle
        pollInFlight = true
        lock.unlock()
        eventsQueue.async { [self] in
            let outcome: Result<[[String: Any]], Error>?
            do {
                var active = currentHandle
                if active == 0 { active = try recover(after: 0) }
                let reply = try call(active, "host.events", ["after": lastEvent, "waitMs": 15000])
                if let error = reply["error"] as? [String: Any] { throw BridgeError(error["message"] as? String ?? "Desktop events unavailable") }
                let events = reply["result"] as? [[String: Any]] ?? []
                for event in events { if let id = event["id"] as? NSNumber { lastEvent = max(lastEvent, id.uint64Value) } }
                outcome = .success(events)
            } catch {
                outcome = session().1 ? nil : .failure(error)
            }
            lock.lock()
            pollInFlight = false
            lock.unlock()
            if let outcome { completion(outcome) }
        }
    }

    func close() {
        lock.lock()
        if closed { lock.unlock(); return }
        closed = true
        let currentHandle = handle
        handle = 0
        lock.unlock()
        // Go cancels outstanding reads first. Do not wait on a serial queue
        // that may still be downloading a subscription while the app quits.
        if currentHandle != 0 { GopurrDesktopClose(currentHandle) }
    }

    private func open() throws {
        guard let helper = Bundle.main.url(forResource: "gopurr-desktop", withExtension: nil),
              let frontend = Bundle.main.executableURL else { throw BridgeError("The desktop helper is missing") }
        let options: [String: Any] = ["home": home.path, "executable": helper.path, "frontend": frontend.path,
            "frontendTray": true, "productionHome": Bundle.main.object(forInfoDictionaryKey: "GopurrDataDirectory") as? String == "Gopurr"]
        let json = String(decoding: try JSONSerialization.data(withJSONObject: options), as: UTF8.self)
        let result = try json.withCString { try decode(GopurrDesktopOpen(UnsafeMutablePointer(mutating: $0))) }
        if let failure = result["error"] as? [String: Any] { throw BridgeError(failure["message"] as? String ?? "Desktop startup failed") }
        guard let id = result["handle"] as? NSNumber, id.uint64Value != 0 else { throw BridgeError("Invalid desktop handle") }
        lock.lock()
        let wasClosed = closed
        if !wasClosed { handle = id.uint64Value }
        let readyHandler = wasClosed ? nil : onReadyHandler
        lock.unlock()
        if wasClosed { GopurrDesktopClose(id.uint64Value); throw BridgeError("The desktop service is closed") }
        if let readyHandler { DispatchQueue.main.async { readyHandler() } }
    }

    private func call(_ currentHandle: UInt64, _ method: String, _ params: Any?) throws -> [String: Any] {
        let reply = try invoke(currentHandle, method, params)
        guard shouldRecover(reply) else { return reply }
        // One replacement. A helper that exits again surfaces the error instead of looping.
        let replacement = try recover(after: currentHandle)
        return try invoke(replacement, method, params)
    }

    /// `closed` is the handle recover already dropped. Retry it unless the app is quitting.
    private func shouldRecover(_ reply: [String: Any]) -> Bool {
        let code = (reply["error"] as? [String: Any])?["code"] as? String
        if code == "backend_exited" { return true }
        return code == "closed" && !session().1
    }

    private func invoke(_ currentHandle: UInt64, _ method: String, _ params: Any?) throws -> [String: Any] {
        let json = String(decoding: try JSONSerialization.data(withJSONObject: ["method": method, "params": params ?? [:]]), as: UTF8.self)
        return try json.withCString { try decode(GopurrDesktopCall(currentHandle, UnsafeMutablePointer(mutating: $0))) }
    }

    /// Starts a new desktop helper after the previous process exited. Concurrent
    /// callers share one restart. Quit sets `closed` first and must not reopen.
    private func recover(after dead: UInt64) throws -> UInt64 {
        try recoverQueue.sync {
            let current = session()
            if current.1 { throw BridgeError("The desktop service is closed") }
            if current.0 != 0 && current.0 != dead { return current.0 }
            lock.lock()
            if !closed && (handle == dead || handle == 0) { handle = 0 }
            let stillClosed = closed
            lock.unlock()
            if stillClosed { throw BridgeError("The desktop service is closed") }
            if dead != 0 { GopurrDesktopClose(dead) }
            try open()
            let next = session()
            if next.1 || next.0 == 0 { throw BridgeError("The desktop service is closed") }
            return next.0
        }
    }

    private func decode(_ pointer: UnsafeMutablePointer<CChar>?) throws -> [String: Any] {
        guard let pointer else { throw BridgeError("Empty desktop response") }
        defer { GopurrFree(pointer) }
        guard let value = try JSONSerialization.jsonObject(with: Data(String(cString: pointer).utf8)) as? [String: Any] else {
            throw BridgeError("Invalid desktop response")
        }
        return value
    }
}
