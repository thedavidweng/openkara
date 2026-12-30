import Foundation
import MusicKit

private struct AuthPayload: Encodable {
    let status: String
    let developer_token: String?
    let user_token: String?
    let storefront: String?
    let can_play_catalog: Bool
    let has_cloud_library: Bool
    let error: String?
}

private func statusCode(_ status: MusicAuthorization.Status) -> Int32 {
    switch status {
    case .notDetermined: return 0
    case .denied: return 1
    case .restricted: return 2
    case .authorized: return 3
    @unknown default: return 0
    }
}

private func statusName(_ status: MusicAuthorization.Status) -> String {
    switch status {
    case .notDetermined: return "not_determined"
    case .denied: return "denied"
    case .restricted: return "restricted"
    case .authorized: return "authorized"
    @unknown default: return "unknown"
    }
}

private func encodePayload(_ payload: AuthPayload) -> UnsafeMutablePointer<CChar>? {
    let encoder = JSONEncoder()
    guard let data = try? encoder.encode(payload),
          let text = String(data: data, encoding: .utf8) else {
        return strdup("{\"status\":\"error\",\"can_play_catalog\":false,\"has_cloud_library\":false,\"error\":\"encode failed\"}")
    }
    return strdup(text)
}

private final class ResultBox<T>: @unchecked Sendable {
    var value: T?
}

private func runAuth(requestPermission: Bool, ignoreCache: Bool) -> UnsafeMutablePointer<CChar>? {
    let sem = DispatchSemaphore(value: 0)
    let box = ResultBox<AuthPayload>()

    Task.detached(priority: .userInitiated) {
        let status: MusicAuthorization.Status
        if requestPermission {
            status = await MusicAuthorization.request()
        } else {
            status = MusicAuthorization.currentStatus
        }

        guard status == .authorized else {
            box.value = AuthPayload(
                status: statusName(status),
                developer_token: nil,
                user_token: nil,
                storefront: nil,
                can_play_catalog: false,
                has_cloud_library: false,
                error: nil
            )
            sem.signal()
            return
        }

        let options: MusicTokenRequestOptions = ignoreCache ? [.ignoreCache] : []
        var devToken: String?
        var userToken: String?
        var errMsg: String?

        do {
            let tokenProvider = DefaultMusicTokenProvider()
            let dt = try await tokenProvider.developerToken(options: options)
            devToken = dt
            let userProvider = MusicUserTokenProvider()
            userToken = try await userProvider.userToken(for: dt, options: options)
        } catch {
            errMsg = String(describing: error)
        }

        let storefront = try? await MusicDataRequest.currentCountryCode
        let sub = try? await MusicSubscription.current

        box.value = AuthPayload(
            status: statusName(status),
            developer_token: devToken,
            user_token: userToken,
            storefront: storefront?.lowercased(),
            can_play_catalog: sub?.canPlayCatalogContent ?? false,
            has_cloud_library: sub?.hasCloudLibraryEnabled ?? false,
            error: errMsg
        )
        sem.signal()
    }

    sem.wait()
    let payload = box.value ?? AuthPayload(
        status: "error",
        developer_token: nil,
        user_token: nil,
        storefront: nil,
        can_play_catalog: false,
        has_cloud_library: false,
        error: "MusicKit authorization returned no result"
    )
    return encodePayload(payload)
}

@_cdecl("openkara_musickit_status")
public func openkara_musickit_status() -> Int32 {
    return statusCode(MusicAuthorization.currentStatus)
}

@_cdecl("openkara_musickit_authorize")
public func openkara_musickit_authorize(_ ignoreCache: Int32) -> UnsafeMutablePointer<CChar>? {
    return runAuth(requestPermission: true, ignoreCache: ignoreCache != 0)
}

@_cdecl("openkara_musickit_refresh")
public func openkara_musickit_refresh(_ ignoreCache: Int32) -> UnsafeMutablePointer<CChar>? {
    return runAuth(requestPermission: false, ignoreCache: ignoreCache != 0)
}

@_cdecl("openkara_musickit_free")
public func openkara_musickit_free(_ ptr: UnsafeMutablePointer<CChar>?) {
    if let ptr {
        free(ptr)
    }
}
