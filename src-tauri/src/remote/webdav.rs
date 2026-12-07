use crate::{
    commands::error::{CommandError, CommandResult},
    config::RegisteredLibrary,
    library::error::LibraryError,
};
use openkara_remote::{RepositoryStorage as CoreRepositoryStorage, WebDavStorage};
use std::{fs, path::Path};

use super::provider::RepositoryStorage;
use super::types::{
    load_remote_credential, slugify_display_name, store_remote_credential,
    stored_webdav_server_url, RemoteAuthPayloadInput, StoredWebDavSecret, WebDavSecret,
    WebDavSessionData,
};

pub(crate) fn normalize_server_url(raw: &str) -> CommandResult<String> {
    openkara_remote::webdav::normalize_server_url(raw).map_err(CommandError::from)
}

pub(crate) fn normalize_webdav_root_path(raw: Option<&str>, fallback_display_name: &str) -> String {
    let candidate = raw.unwrap_or_default().trim().trim_matches('/');
    if candidate.is_empty() {
        format!("/{}", slugify_display_name(fallback_display_name))
    } else {
        format!("/{}", candidate)
    }
}

pub(crate) fn join_url(base: &str, relative: &str) -> CommandResult<String> {
    openkara_remote::webdav::join_url(base, relative).map_err(CommandError::from)
}

pub(crate) fn remote_path_display_from_url(url: &str) -> String {
    openkara_remote::webdav::remote_path_display_from_url(url)
}

pub(crate) fn webdav_storage(secret: &WebDavSecret) -> CommandResult<WebDavStorage> {
    WebDavStorage::new(
        &secret.root_url,
        secret.username.clone(),
        secret.password.clone(),
    )
    .map_err(CommandError::from)
}

pub(crate) fn parse_webdav_payload(
    payload: Option<serde_json::Value>,
) -> CommandResult<WebDavSessionData> {
    let payload = payload.ok_or_else(|| {
        CommandError::from(LibraryError::Internal(
            "WebDAV connection details are required for this provider".to_owned(),
        ))
    })?;

    match serde_json::from_value::<RemoteAuthPayloadInput>(payload).map_err(|error| {
        CommandError::from(LibraryError::Internal(format!(
            "invalid remote auth payload: {error}"
        )))
    })? {
        RemoteAuthPayloadInput::WebDav {
            server_url,
            username,
            password,
            root_path,
        } => {
            if server_url.trim().is_empty() {
                return Err(CommandError::from(LibraryError::Internal(
                    "WebDAV server URL cannot be empty".to_owned(),
                )));
            }
            if username.trim().is_empty() {
                return Err(CommandError::from(LibraryError::Internal(
                    "WebDAV username cannot be empty".to_owned(),
                )));
            }
            if password.trim().is_empty() {
                return Err(CommandError::from(LibraryError::Internal(
                    "WebDAV password cannot be empty".to_owned(),
                )));
            }

            Ok(WebDavSessionData {
                server_url: normalize_server_url(&server_url)?,
                username,
                password,
                root_path: root_path.map(|value| value.trim().to_owned()),
            })
        }
    }
}

pub(crate) fn store_webdav_secret(
    app_data_dir: &Path,
    library_id: &str,
    username: String,
    password: String,
) -> CommandResult<()> {
    store_remote_credential(
        app_data_dir,
        library_id,
        &StoredWebDavSecret { username, password },
    )
}

pub(crate) fn load_webdav_secret(
    app_data_dir: &Path,
    library: &RegisteredLibrary,
) -> CommandResult<WebDavSecret> {
    let remote_root_url = library
        .remote_root_locator()
        .ok_or_else(|| {
            CommandError::from(LibraryError::Internal(
                "remote repository is missing a remote locator".to_string(),
            ))
        })?
        .to_owned();
    if let Some(secret) = load_remote_credential::<StoredWebDavSecret>(app_data_dir, library.id())?
    {
        return Ok(WebDavSecret {
            root_url: remote_root_url,
            username: secret.username,
            password: secret.password,
        });
    }
    Err(CommandError::from(LibraryError::Internal(
        "missing stored credentials for the remote repository".to_owned(),
    )))
}

struct WebDavBootstrapStorage {
    storage: WebDavStorage,
}

impl WebDavBootstrapStorage {
    fn new(library: &RegisteredLibrary, secret: &WebDavSecret) -> CommandResult<Self> {
        let server_url = stored_webdav_server_url(library)?;
        let storage = WebDavStorage::with_server_and_root(
            &server_url,
            &secret.root_url,
            secret.username.clone(),
            secret.password.clone(),
        )
        .map_err(CommandError::from)?;
        Ok(Self { storage })
    }
}

impl super::bootstrap::RemoteBootstrapStorage for WebDavBootstrapStorage {
    fn location_label(&self) -> &'static str {
        "WebDAV path"
    }

    fn ensure_layout(&mut self) -> CommandResult<()> {
        self.storage
            .ensure_collection("")
            .map_err(CommandError::from)?;
        for directory in ["media", "media-g", "stems", "artwork"] {
            self.storage
                .ensure_collection(directory)
                .map_err(CommandError::from)?;
        }
        Ok(())
    }

    fn marker_exists(&mut self) -> CommandResult<bool> {
        Ok(self
            .storage
            .stat(".openkara-library")
            .map_err(CommandError::from)?
            .is_some())
    }

    fn upload_marker(&mut self, marker_bytes: &[u8]) -> CommandResult<()> {
        self.storage
            .write_new(".openkara-library", marker_bytes)
            .map_err(CommandError::from)?;
        Ok(())
    }

    fn probe_committed_database(
        &mut self,
    ) -> CommandResult<Option<super::bootstrap::CommittedDatabaseProbe>> {
        use super::bootstrap::CommittedDatabaseProbe;
        use super::manifest::{RepositoryManifest, MANIFEST_PATH};
        let mut manifest_bytes = Vec::new();
        if self
            .storage
            .stat(MANIFEST_PATH)
            .map_err(CommandError::from)?
            .is_some()
        {
            self.storage
                .read(MANIFEST_PATH, &mut manifest_bytes)
                .map_err(CommandError::from)?;
            let manifest: RepositoryManifest =
                serde_json::from_slice(&manifest_bytes).map_err(|error| {
                    CommandError::from(LibraryError::Internal(format!(
                        "failed to parse WebDAV repository manifest: {error}"
                    )))
                })?;
            let revision = self
                .storage
                .stat(MANIFEST_PATH)
                .map_err(CommandError::from)?
                .and_then(|m| m.revision);
            return Ok(Some(CommittedDatabaseProbe {
                revision,
                database_path: manifest.database_path,
                generation: manifest.generation,
                database_size_bytes: Some(manifest.database_size_bytes),
                database_sha256: Some(manifest.database_sha256),
            }));
        }
        let metadata = self
            .storage
            .stat("openkara.db")
            .map_err(CommandError::from)?;
        Ok(metadata.map(|m| CommittedDatabaseProbe {
            revision: m.revision,
            database_path: "openkara.db".to_owned(),
            generation: 0,
            database_size_bytes: None,
            database_sha256: None,
        }))
    }

    fn download_database(&mut self, database_path: &str, destination: &Path) -> CommandResult<()> {
        let mut file = fs::File::create(destination).map_err(|error| {
            CommandError::from(LibraryError::Internal(format!(
                "failed to create {}: {error}",
                destination.display()
            )))
        })?;
        self.storage
            .read(database_path, &mut file)
            .map_err(CommandError::from)?;
        Ok(())
    }

    fn upload_database(&mut self, source: &Path) -> CommandResult<Option<String>> {
        let bytes = fs::read(source).map_err(|error| {
            CommandError::from(LibraryError::Internal(format!(
                "failed to read {}: {error}",
                source.display()
            )))
        })?;
        let metadata = self
            .storage
            .write_new("openkara.db", &bytes)
            .map_err(CommandError::from)?;
        Ok(metadata.revision)
    }
}

pub(crate) fn initialize_or_sync_webdav_library(
    _app_data_dir: &Path,
    library: &RegisteredLibrary,
    secret: &WebDavSecret,
) -> CommandResult<Option<String>> {
    let mut storage = WebDavBootstrapStorage::new(library, secret)?;
    super::bootstrap::bootstrap_remote_library(
        super::bootstrap::BootstrapMode::CreateOrOpen,
        library,
        &mut storage,
    )
}

pub(crate) fn refresh_existing_webdav_library(
    _app_data_dir: &Path,
    library: &RegisteredLibrary,
    secret: &WebDavSecret,
) -> CommandResult<Option<String>> {
    let mut storage = WebDavBootstrapStorage::new(library, secret)?;
    super::bootstrap::bootstrap_remote_library(
        super::bootstrap::BootstrapMode::RequireExisting,
        library,
        &mut storage,
    )
}

pub(crate) fn delete_relative_path_from_remote(
    secret: &WebDavSecret,
    relative_path: &str,
) -> CommandResult<()> {
    let storage = webdav_storage(secret)?;
    if relative_path.is_empty() {
        // Library deletion passes an empty path to mean the repository root.
        return storage.delete_root().map_err(CommandError::from);
    }
    storage.delete(relative_path).map_err(CommandError::from)
}

/// The app-side WebDAV adapter keeps only Register Repository, the
/// Reauthorize/Relocate reopen and remote deletion: WebDAV repositories read
/// and publish through the Remote Repository core.
pub(crate) struct WebDAVProvider<'a> {
    app_data_dir: &'a Path,
    secret: WebDavSecret,
    library: &'a RegisteredLibrary,
}

impl<'a> WebDAVProvider<'a> {
    pub(crate) fn new(
        app_data_dir: &'a Path,
        secret: WebDavSecret,
        library: &'a RegisteredLibrary,
    ) -> Self {
        Self {
            app_data_dir,
            secret,
            library,
        }
    }
}

impl RepositoryStorage for WebDAVProvider<'_> {
    fn delete_path(&self, relative_path: &str) -> CommandResult<()> {
        delete_relative_path_from_remote(&self.secret, relative_path)
    }

    fn initialize_or_sync(&self) -> CommandResult<Option<String>> {
        initialize_or_sync_webdav_library(self.app_data_dir, self.library, &self.secret)
    }

    fn refresh_existing(&self) -> CommandResult<Option<String>> {
        refresh_existing_webdav_library(self.app_data_dir, self.library, &self.secret)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{
        cache,
        config::{RemoteLibraryConnectionConfig, RemoteLibraryProvider},
        library::Song,
        library_root::LibraryRoot,
    };
    use std::{
        collections::{HashMap, HashSet},
        net::{Ipv4Addr, SocketAddrV4, TcpListener},
        sync::{Arc, Mutex},
        thread::{self, JoinHandle},
    };
    use tempfile::tempdir;
    use tiny_http::{Header, Method as HttpMethod, Response, Server, StatusCode as HttpStatusCode};

    #[test]
    fn normalize_server_url_adds_trailing_slash() {
        let result =
            normalize_server_url("https://webdav.example.com/path").expect("URL should normalize");
        assert_eq!(result, "https://webdav.example.com/path/");
    }

    #[test]
    fn normalize_server_url_preserves_existing_trailing_slash() {
        let result =
            normalize_server_url("https://webdav.example.com/").expect("URL should normalize");
        assert_eq!(result, "https://webdav.example.com/");
    }

    #[test]
    fn normalize_server_url_preserves_subdirectory_with_slash() {
        let result = normalize_server_url("https://server.com/dav/").expect("URL should normalize");
        assert_eq!(result, "https://server.com/dav/");
    }

    #[test]
    fn normalize_server_url_rejects_invalid_url() {
        let result = normalize_server_url("not a url");
        assert!(result.is_err());
    }

    #[test]
    fn normalize_webdav_root_path_defaults_to_slugified_display_name() {
        let result = normalize_webdav_root_path(None, "My Karaoke");
        assert!(result.starts_with("/my-") || result.starts_with("/My-"));
    }

    #[test]
    fn normalize_webdav_root_path_strips_leading_trailing_slashes() {
        assert_eq!(
            normalize_webdav_root_path(Some("///my/path///"), "fallback"),
            "/my/path"
        );
    }

    #[test]
    fn normalize_webdav_root_path_adds_leading_slash() {
        assert_eq!(
            normalize_webdav_root_path(Some("music/karaoke"), "fallback"),
            "/music/karaoke"
        );
    }

    #[test]
    fn join_url_combines_base_and_relative_segments() {
        let result = join_url("https://server.com/dav/", "library/songs").expect("URL should join");
        assert_eq!(result, "https://server.com/dav/library/songs");
    }

    #[test]
    fn remote_path_display_renders_host_and_path() {
        let display = remote_path_display_from_url("https://dav.example.com/share/OpenKara/");
        assert_eq!(display, "dav.example.com/share/OpenKara");
    }

    #[test]
    fn remote_path_display_falls_back_to_raw_string_on_parse_failure() {
        let display = remote_path_display_from_url("not-a-valid-url");
        assert_eq!(display, "not-a-valid-url");
    }

    /// The test server accepts any credentials, so each test uses a fresh one.
    fn test_password() -> String {
        uuid::Uuid::new_v4().to_string()
    }

    struct TestWebDavServer {
        base_url: String,
        directories: Arc<Mutex<HashSet<String>>>,
        files: Arc<Mutex<HashMap<String, Vec<u8>>>>,
        server: Option<Arc<Server>>,
        thread: Option<JoinHandle<()>>,
    }

    impl TestWebDavServer {
        fn start() -> Self {
            let listener = TcpListener::bind(SocketAddrV4::new(Ipv4Addr::LOCALHOST, 0)).unwrap();
            let address = listener.local_addr().unwrap();
            let server = Arc::new(Server::from_listener(listener, None).unwrap());
            let directories = Arc::new(Mutex::new(HashSet::from(["/".to_owned()])));
            let files = Arc::new(Mutex::new(HashMap::new()));
            let thread_directories = Arc::clone(&directories);
            let thread_files = Arc::clone(&files);
            let thread_server = Arc::clone(&server);
            let thread = thread::spawn(move || {
                while let Ok(request) = thread_server.recv() {
                    respond_to_webdav_request(request, &thread_directories, &thread_files);
                }
            });

            Self {
                base_url: format!("http://127.0.0.1:{}/", address.port()),
                directories,
                files,
                server: Some(server),
                thread: Some(thread),
            }
        }

        fn directory_exists(&self, path: &str) -> bool {
            self.directories.lock().unwrap().contains(path)
        }

        fn file(&self, path: &str) -> Option<Vec<u8>> {
            self.files.lock().unwrap().get(path).cloned()
        }
    }

    impl Drop for TestWebDavServer {
        fn drop(&mut self) {
            if let Some(server) = self.server.take() {
                server.unblock();
            }
            if let Some(thread) = self.thread.take() {
                thread.join().unwrap();
            }
        }
    }

    fn respond_to_webdav_request(
        mut request: tiny_http::Request,
        directories: &Arc<Mutex<HashSet<String>>>,
        files: &Arc<Mutex<HashMap<String, Vec<u8>>>>,
    ) {
        let path = request.url().split('?').next().unwrap_or("/").to_owned();
        match *request.method() {
            HttpMethod::Head => {
                let exists = if path.ends_with('/') {
                    directories.lock().unwrap().contains(&path)
                } else {
                    files.lock().unwrap().contains_key(&path)
                };
                let status = if exists { 204 } else { 404 };
                let _ = request.respond(Response::empty(HttpStatusCode(status)));
            }
            HttpMethod::Put => {
                let mut body = Vec::new();
                request.as_reader().read_to_end(&mut body).unwrap();
                files.lock().unwrap().insert(path, body);
                let mut response = Response::empty(HttpStatusCode(201));
                response.add_header(Header::from_bytes("ETag", b"test-etag").unwrap());
                let _ = request.respond(response);
            }
            HttpMethod::Get => {
                let body = files.lock().unwrap().get(&path).cloned();
                match body {
                    Some(body) => {
                        let mut response =
                            Response::from_data(body).with_status_code(HttpStatusCode(200));
                        response.add_header(Header::from_bytes("ETag", b"test-etag").unwrap());
                        let _ = request.respond(response);
                    }
                    None => {
                        let _ = request.respond(Response::empty(HttpStatusCode(404)));
                    }
                }
            }
            HttpMethod::NonStandard(ref method) if method.as_str() == "MKCOL" => {
                directories.lock().unwrap().insert(path);
                let _ = request.respond(Response::empty(HttpStatusCode(201)));
            }
            _ => {
                let _ = request.respond(Response::empty(HttpStatusCode(405)));
            }
        }
    }

    fn test_remote_library(
        root_path: &Path,
        server_url: &str,
        root_url: &str,
    ) -> RegisteredLibrary {
        RegisteredLibrary::remote(
            "remote-webdav-test".to_owned(),
            "Remote WebDAV Test".to_owned(),
            RemoteLibraryProvider::WebDav,
            "openkara".to_owned(),
            root_url.to_owned(),
            "127.0.0.1/OpenKara".to_owned(),
            Some(RemoteLibraryConnectionConfig::WebDav {
                server_url: server_url.to_owned(),
            }),
            Some(root_path.join("openkara.db").to_string_lossy().into_owned()),
            None,
        )
    }

    #[test]
    fn webdav_initializes_and_reopens_remote_library() {
        let server = TestWebDavServer::start();
        let app_data_dir = tempdir().unwrap();
        let first_working_copy = tempdir().unwrap();
        let root_url = join_url(&server.base_url, "OpenKara/").unwrap();
        let secret = WebDavSecret {
            root_url: root_url.clone(),
            username: "openkara".to_owned(),
            password: test_password(),
        };
        let first_library =
            test_remote_library(first_working_copy.path(), &server.base_url, &root_url);

        initialize_or_sync_webdav_library(app_data_dir.path(), &first_library, &secret)
            .expect("new WebDAV remote repository should initialize");
        let local_root = LibraryRoot::open(first_working_copy.path()).unwrap();
        let media_path = local_root.media_path("song-1", "wav");
        fs::write(&media_path, b"openkara test audio").unwrap();
        let connection = cache::open_database(&local_root.database_path()).unwrap();
        cache::upsert_song(
            &connection,
            &Song {
                hash: "song-1".to_owned(),
                file_path: Some("media/song-1.wav".to_owned()),
                cdg_path: None,
                media_g_container: None,
                instrumental: true,
                language: None,
                audio_source_kind: "original".to_owned(),
                title: Some("Remote Song".to_owned()),
                artist: Some("OpenKara".to_owned()),
                album: None,
                duration_ms: 1_000,
                cover_art: None,
                has_cover_art: false,
                artwork_thumb_path: None,
                imported_at: 1,
                original_ext: Some("wav".to_owned()),
            },
        )
        .unwrap();

        let storage = webdav_storage(&secret).unwrap();
        for relative_path in ["media/song-1.wav", "openkara.db"] {
            let bytes = fs::read(first_working_copy.path().join(relative_path)).unwrap();
            storage
                .write_new(relative_path, &bytes)
                .expect("working copy file should upload");
        }

        assert!(server.directory_exists("/OpenKara/"));
        assert!(server.directory_exists("/OpenKara/media/"));
        assert!(server.directory_exists("/OpenKara/media-g/"));
        assert!(server.directory_exists("/OpenKara/stems/"));
        assert_eq!(
            server.file("/OpenKara/media/song-1.wav").as_deref(),
            Some(b"openkara test audio".as_slice())
        );
        assert!(server.file("/OpenKara/openkara.db").is_some());

        let second_working_copy = tempdir().unwrap();
        let second_library =
            test_remote_library(second_working_copy.path(), &server.base_url, &root_url);
        initialize_or_sync_webdav_library(app_data_dir.path(), &second_library, &secret)
            .expect("existing WebDAV remote repository should reopen");
        let second_root = LibraryRoot::open(second_working_copy.path()).unwrap();
        let second_connection = cache::open_database(&second_root.database_path()).unwrap();
        let songs = cache::list_songs(&second_connection).unwrap();

        assert_eq!(songs.len(), 1);
        assert_eq!(songs[0].title.as_deref(), Some("Remote Song"));
        assert_eq!(songs[0].file_path.as_deref(), Some("media/song-1.wav"));
    }

    #[test]
    fn webdav_refresh_existing_rejects_empty_remote_location() {
        let server = TestWebDavServer::start();
        let app_data_dir = tempdir().unwrap();
        let working_copy = tempdir().unwrap();
        let root_url = join_url(&server.base_url, "MovedOpenKara/").unwrap();
        let secret = WebDavSecret {
            root_url: root_url.clone(),
            username: "openkara".to_owned(),
            password: test_password(),
        };
        let library = test_remote_library(working_copy.path(), &server.base_url, &root_url);

        let error = refresh_existing_webdav_library(app_data_dir.path(), &library, &secret)
            .expect_err("empty WebDAV path should not be initialized during relocation");

        assert!(error.message.contains("not an OpenKara remote repository"));
        assert!(!server.directory_exists("/MovedOpenKara/"));
        assert!(server.file("/MovedOpenKara/openkara.db").is_none());
    }

    #[test]
    fn webdav_storage_read_streams_full_body_to_sink() {
        // Regression for issue #205: the full-file download now streams the
        let server = TestWebDavServer::start();
        let secret = WebDavSecret {
            root_url: server.base_url.clone(),
            username: "openkara".to_owned(),
            password: test_password(),
        };
        let storage = webdav_storage(&secret).unwrap();
        let body: Vec<u8> = (0..200_000).map(|i| (i % 256) as u8).collect();
        storage.write_new("song.bin", &body).unwrap();

        let mut sink = Vec::new();
        storage.read("song.bin", &mut sink).unwrap();
        assert_eq!(sink, body, "streamed file matches");
    }
}
