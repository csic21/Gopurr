import Foundation

/// Owns one Go runtime with serialized startup and concurrent RPC/delay workers.
/// The UI thread never waits for core I/O.
final class EngineBridge: @unchecked Sendable {
    private let openQueue = DispatchQueue(label: "io.github.gopurr.native.engine.open", qos: .userInitiated)
    private let rpcQueue = DispatchQueue(label: "io.github.gopurr.native.engine.rpc", qos: .userInitiated, attributes: .concurrent)
    private let delayQueue = DispatchQueue(label: "io.github.gopurr.native.engine.delay", qos: .utility, attributes: .concurrent)
    private let lock = NSLock()
    private let home: URL
    private var handle: UInt64 = 0
    private var closed = false

    private func session() -> (UInt64, Bool) {
        lock.lock(); defer { lock.unlock() }
        return (handle, closed)
    }

    private func targetQueue(for request: Any?) -> DispatchQueue {
        if (request as? [String: Any])?["method"] as? String == "proxies.delay" {
            return delayQueue
        }
        return rpcQueue
    }

    init(home: URL) {
        self.home = home
    }

    func dispatch(_ request: Any?, completion: @escaping (Result<Any, Error>) -> Void) {
        let target = targetQueue(for: request)
        let current = session()
        if current.1 {
            target.async { completion(.failure(BridgeError("The native engine is closed"))) }
            return
        }
        if current.0 != 0 {
            runCall(request, on: target, completion: completion)
            return
        }
        openQueue.async { [self] in
            do {
                let initial = session()
                guard !initial.1 else { throw BridgeError("The native engine is closed") }
                if initial.0 == 0 { try open() }
                let ready = session()
                guard !ready.1, ready.0 != 0 else { throw BridgeError("The native engine is closed") }
                runCall(request, on: target, completion: completion)
            } catch {
                completion(.failure(error))
            }
        }
    }

    private func runCall(_ request: Any?, on target: DispatchQueue, completion: @escaping (Result<Any, Error>) -> Void) {
        target.async { [self] in
            do {
                let current = session()
                guard !current.1, current.0 != 0 else {
                    throw BridgeError("The native engine is closed")
                }
                guard let request, JSONSerialization.isValidJSONObject(request) else {
                    throw BridgeError("An engine request must be a JSON object")
                }
                let data = try JSONSerialization.data(withJSONObject: request)
                let json = String(decoding: data, as: UTF8.self)
                let response = try json.withCString {
                    try decode(GopurrCall(current.0, UnsafeMutablePointer(mutating: $0)), checkError: false)
                }
                // Keep the stable Go result/error envelope for every host.
                completion(.success(response))
            } catch {
                completion(.failure(error))
            }
        }
    }

    /// Called at process termination, after the system stopped UI work.
    func close() {
        lock.lock()
        if closed { lock.unlock(); return }
        closed = true
        let currentHandle = handle
        handle = 0
        lock.unlock()
        if currentHandle != 0 {
            GopurrClose(currentHandle)
        }
    }

    private func open() throws {
        let options = try JSONSerialization.data(withJSONObject: ["home": home.path])
        let response = try String(decoding: options, as: UTF8.self).withCString {
            try decode(GopurrOpen(UnsafeMutablePointer(mutating: $0)))
        }
        guard let number = response["handle"] as? NSNumber, number.uint64Value != 0 else {
            throw BridgeError("The engine did not return a valid handle")
        }
        lock.lock()
        let wasClosed = closed
        if !wasClosed { handle = number.uint64Value }
        lock.unlock()
        if wasClosed {
            GopurrClose(number.uint64Value)
            throw BridgeError("The native engine is closed")
        }
    }

    private func decode(_ pointer: UnsafeMutablePointer<CChar>?, checkError: Bool = true) throws -> [String: Any] {
        guard let pointer else { throw BridgeError("The engine returned an empty response") }
        defer { GopurrFree(pointer) }
        let data = Data(String(cString: pointer).utf8)
        guard let result = try JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            throw BridgeError("The engine returned an invalid response")
        }
        if checkError, let failure = result["error"] as? [String: Any] {
            throw BridgeError(failure["message"] as? String ?? "The engine request failed")
        }
        return result
    }
}

struct BridgeError: LocalizedError {
    let message: String
    init(_ message: String) { self.message = message }
    var errorDescription: String? { message }
}
