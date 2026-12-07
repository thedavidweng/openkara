use std::{
    fs,
    io::Write,
    path::{Path, PathBuf},
};

use openkara_lib::{
    cache,
    commands::{
        error::{ErrorCode, FallbackAction},
        import::{
            get_library_from_connection, import_songs_from_paths,
            import_songs_from_paths_with_options, ImportSongsOptions,
        },
    },
    library_root::LibraryRoot,
};
use rusqlite::Connection;

fn fixture_path(filename: &str) -> String {
    PathBuf::from(env!("CARGO_MANIFEST_DIR"))
        .join("tests")
        .join("fixtures")
        .join("metadata")
        .join(filename)
        .display()
        .to_string()
}

fn audio_fixture_path(filename: &str) -> PathBuf {
    PathBuf::from(env!("CARGO_MANIFEST_DIR"))
        .join("tests")
        .join("fixtures")
        .join("audio")
        .join(filename)
}

fn temp_library() -> (tempfile::TempDir, LibraryRoot) {
    let tmp = tempfile::tempdir().expect("temp dir should create");
    let lib = LibraryRoot::create(tmp.path().join("lib").as_path()).expect("library should create");
    (tmp, lib)
}

fn write_sample_cdg(path: &Path) {
    let mut packet = [0_u8; 24];
    packet[0] = 0x09;
    packet[1] = 0x01;
    fs::write(path, packet).expect("cdg fixture should write");
}

#[test]
fn imports_fixture_audio_and_persists_library_rows() {
    let connection = Connection::open_in_memory().expect("in-memory database should open");
    cache::apply_migrations(&connection).expect("migrations should succeed");
    let (_tmp, library) = temp_library();

    let result = import_songs_from_paths(
        &connection,
        &library,
        &[fixture_path("fixture.mp3"), fixture_path("fixture.flac")],
    );

    assert_eq!(result.imported.len(), 2);
    assert!(result.failed.is_empty());
    assert_eq!(
        result.imported[0].title.as_deref(),
        Some("Fixture Song MP3")
    );
    assert_eq!(
        result.imported[1].title.as_deref(),
        Some("Fixture Song FLAC")
    );
    assert_eq!(result.imported[0].hash.len(), 64);

    let library = get_library_from_connection(&connection).expect("library listing should succeed");
    assert_eq!(library.len(), 2);
}

/// #206: a truncated/partial file left at the content-addressed media path from
/// an interrupted copy must not be silently accepted on re-import. The import
/// must re-copy so the on-disk media ends up byte-identical (equal size and
/// sha256) to the source.
#[test]
fn reimport_repairs_truncated_content_addressed_media() {
    let connection = Connection::open_in_memory().expect("in-memory database should open");
    cache::apply_migrations(&connection).expect("migrations should succeed");
    let (_tmp, library) = temp_library();

    let source = fixture_path("fixture.mp3");
    let source_bytes = fs::read(&source).expect("fixture bytes should read");

    // First import lands a complete copy at the canonical path.
    let first = import_songs_from_paths(&connection, &library, std::slice::from_ref(&source));
    assert_eq!(first.imported.len(), 1);
    let media_rel = first.imported[0]
        .file_path
        .clone()
        .expect("imported song should have a file path");
    let media_abs = library.resolve(&media_rel);
    assert_eq!(
        fs::read(&media_abs).expect("media bytes should read"),
        source_bytes,
        "first import should copy the source verbatim"
    );

    // Simulate a truncated leftover from a crash/ENOSPC mid-copy: the file
    // "exists" at the canonical path but holds fewer bytes than the source.
    fs::write(&media_abs, &source_bytes[..source_bytes.len() / 2])
        .expect("truncation should write");
    assert!(
        fs::metadata(&media_abs).unwrap().len() < source_bytes.len() as u64,
        "media file should now be truncated"
    );

    // Re-importing the same source must repair the truncated file.
    let second = import_songs_from_paths(&connection, &library, std::slice::from_ref(&source));
    assert_eq!(second.imported.len(), 1);
    assert!(second.failed.is_empty());
    assert_eq!(
        fs::read(&media_abs).expect("repaired media bytes should read"),
        source_bytes,
        "re-import must repair the truncated media to match the source exactly"
    );
}

#[test]
fn reports_failures_without_aborting_other_imports() {
    let connection = Connection::open_in_memory().expect("in-memory database should open");
    cache::apply_migrations(&connection).expect("migrations should succeed");
    let (_tmp, library) = temp_library();

    let missing_path = fixture_path("missing.mp3");
    let result = import_songs_from_paths(
        &connection,
        &library,
        &[fixture_path("fixture.m4a"), missing_path.clone()],
    );

    assert_eq!(result.imported.len(), 1);
    assert_eq!(result.failed.len(), 1);
    assert_eq!(result.failed[0].path, missing_path);
    assert_eq!(result.failed[0].error.code, ErrorCode::MediaReadFailed);
    assert_eq!(
        result.failed[0].error.fallback,
        FallbackAction::ReimportSong
    );
    assert!(!result.failed[0].error.retryable);

    let library_songs =
        get_library_from_connection(&connection).expect("library listing should succeed");
    assert_eq!(library_songs.len(), 1);
    assert_eq!(library_songs[0].title.as_deref(), Some("Fixture Song M4A"));
}

#[test]
fn imports_audio_and_matching_cdg_into_media_g_directory() {
    let connection = Connection::open_in_memory().expect("in-memory database should open");
    cache::apply_migrations(&connection).expect("migrations should succeed");
    let (_tmp, library) = temp_library();
    let import_dir = tempfile::tempdir().expect("temp dir should create");
    let audio_path = import_dir.path().join("paired.mp3");
    let cdg_path = import_dir.path().join("paired.cdg");
    fs::copy(fixture_path("fixture.mp3"), &audio_path).expect("fixture audio should copy");
    write_sample_cdg(&cdg_path);

    let result =
        import_songs_from_paths(&connection, &library, &[audio_path.display().to_string()]);

    assert_eq!(result.imported.len(), 1);
    let song = &result.imported[0];
    assert_eq!(song.media_g_container.as_deref(), Some("paired"));
    let expected_cdg_path = format!("media-g/{}.cdg", song.hash);
    assert_eq!(song.cdg_path.as_deref(), Some(expected_cdg_path.as_str()));
    assert!(library.resolve(song.file_path.as_deref().unwrap()).exists());
    assert!(library.resolve(song.cdg_path.as_deref().unwrap()).exists());
}

#[test]
fn imports_mp3g_zip_without_unpacking_it() {
    let connection = Connection::open_in_memory().expect("in-memory database should open");
    cache::apply_migrations(&connection).expect("migrations should succeed");
    let (_tmp, library) = temp_library();
    let zip_dir = tempfile::tempdir().expect("temp dir should create");
    let zip_path = zip_dir.path().join("fixture.zip");
    let file = fs::File::create(&zip_path).expect("zip should create");
    let mut zip = zip::ZipWriter::new(file);
    let options = zip::write::SimpleFileOptions::default();
    zip.start_file("fixture.mp3", options)
        .expect("audio entry should start");
    zip.write_all(&fs::read(fixture_path("fixture.mp3")).expect("fixture audio should read"))
        .expect("audio entry should write");
    zip.start_file("fixture.cdg", options)
        .expect("cdg entry should start");
    zip.write_all(&[0x09_u8; 24])
        .expect("cdg entry should write");
    zip.finish().expect("zip should finish");

    let result = import_songs_from_paths(&connection, &library, &[zip_path.display().to_string()]);

    assert_eq!(result.imported.len(), 1);
    let song = &result.imported[0];
    assert_eq!(song.media_g_container.as_deref(), Some("zip"));
    assert!(song.cdg_path.is_none());
    assert_eq!(
        song.file_path.as_deref(),
        Some(format!("media-g/{}.zip", song.hash).as_str())
    );
    assert!(library.resolve(song.file_path.as_deref().unwrap()).exists());
}

#[test]
fn rejects_standalone_cdg_files_without_matching_audio() {
    let connection = Connection::open_in_memory().expect("in-memory database should open");
    cache::apply_migrations(&connection).expect("migrations should succeed");
    let (_tmp, library) = temp_library();
    let import_dir = tempfile::tempdir().expect("temp dir should create");
    let cdg_path = import_dir.path().join("orphan.cdg");
    write_sample_cdg(&cdg_path);

    let result = import_songs_from_paths(&connection, &library, &[cdg_path.display().to_string()]);

    assert!(result.imported.is_empty());
    assert_eq!(result.failed.len(), 1);
    assert!(result.failed[0]
        .error
        .message
        .contains("does not have a matching audio track"));
}

#[test]
fn explicit_cdg_selection_pairs_only_the_chosen_audio_when_multiple_candidates_exist() {
    let connection = Connection::open_in_memory().expect("in-memory database should open");
    cache::apply_migrations(&connection).expect("migrations should succeed");
    let (_tmp, library) = temp_library();
    let import_dir = tempfile::tempdir().expect("temp dir should create");
    let mp3_path = import_dir.path().join("paired.mp3");
    let m4a_path = import_dir.path().join("paired.m4a");
    let cdg_path = import_dir.path().join("paired.cdg");

    fs::copy(fixture_path("fixture.mp3"), &mp3_path).expect("fixture mp3 should copy");
    fs::copy(fixture_path("fixture.m4a"), &m4a_path).expect("fixture m4a should copy");
    write_sample_cdg(&cdg_path);

    let result = import_songs_from_paths_with_options(
        &connection,
        &library,
        &[
            mp3_path.display().to_string(),
            m4a_path.display().to_string(),
            cdg_path.display().to_string(),
        ],
        &ImportSongsOptions {
            explicit_cdg_by_audio_path: std::collections::HashMap::from([(
                m4a_path.display().to_string(),
                cdg_path.display().to_string(),
            )]),
            skip_cdg_for_audio_paths: vec![mp3_path.display().to_string()],
        },
    );

    assert_eq!(result.imported.len(), 2);

    let paired_song = result
        .imported
        .iter()
        .find(|song| {
            song.file_path
                .as_deref()
                .is_some_and(|path| path.ends_with(".m4a"))
        })
        .expect("m4a song should import");
    assert_eq!(paired_song.media_g_container.as_deref(), Some("paired"));

    let plain_song = result
        .imported
        .iter()
        .find(|song| {
            song.file_path
                .as_deref()
                .is_some_and(|path| path.ends_with(".mp3"))
        })
        .expect("mp3 song should import");
    assert_eq!(plain_song.media_g_container, None);
    assert_eq!(plain_song.cdg_path, None);
}

#[test]
fn imports_mp4_audio_even_when_extension_is_aac() {
    let connection = Connection::open_in_memory().expect("in-memory database should open");
    cache::apply_migrations(&connection).expect("migrations should succeed");
    let (_tmp, library) = temp_library();
    let import_dir = tempfile::tempdir().expect("temp dir should create");
    let aac_path = import_dir.path().join("fixture.aac");

    fs::copy(fixture_path("fixture.m4a"), &aac_path).expect("fixture m4a should copy");

    let result = import_songs_from_paths(&connection, &library, &[aac_path.display().to_string()]);

    assert!(
        result.failed.is_empty(),
        "unexpected failures: {:?}",
        result.failed
    );
    assert_eq!(result.imported.len(), 1);
    assert_eq!(
        result.imported[0].title.as_deref(),
        Some("Fixture Song M4A")
    );
    assert_eq!(result.imported[0].artist.as_deref(), Some("Fixture Artist"));
    assert_eq!(result.imported[0].original_ext.as_deref(), Some("aac"));
    assert!(library
        .resolve(result.imported[0].file_path.as_deref().unwrap())
        .exists());
}

#[test]
fn imports_metadata_less_audio_using_filename_fallbacks() {
    let connection = Connection::open_in_memory().expect("in-memory database should open");
    cache::apply_migrations(&connection).expect("migrations should succeed");
    let (_tmp, library) = temp_library();
    let import_dir = tempfile::tempdir().expect("temp dir should create");
    let wav_path = import_dir.path().join("No Metadata.wav");

    fs::copy(audio_fixture_path("fixture.wav"), &wav_path).expect("fixture wav should copy");

    let result = import_songs_from_paths(&connection, &library, &[wav_path.display().to_string()]);

    let failure_messages = result
        .failed
        .iter()
        .map(|failure| failure.error.message.clone())
        .collect::<Vec<_>>();
    assert!(result.failed.is_empty(), "{failure_messages:?}");
    assert_eq!(result.imported.len(), 1);
    assert_eq!(result.imported[0].title.as_deref(), Some("No Metadata"));
    assert_eq!(result.imported[0].artist, None);
    assert!(result.imported[0].duration_ms > 0);
}

/// Batch import performance regression: 20 tracks embedding byte-identical
/// cover art must produce exactly one pair of content-addressed artwork
/// derivatives (not 20), and a re-import must be near-instant because the
/// derivatives short-circuit on disk.
#[test]
fn batch_import_deduplicates_shared_cover_artwork() {
    let connection = Connection::open_in_memory().expect("in-memory database should open");
    cache::apply_migrations(&connection).expect("migrations should succeed");
    let (_tmp, library) = temp_library();
    let import_dir = tempfile::tempdir().expect("temp dir should create");

    let cover_png = fs::read(fixture_path("cover.png")).expect("cover fixture should read");
    let mut paths = Vec::new();
    for index in 0..20 {
        let path = import_dir.path().join(format!("track-{index:02}.mp3"));
        fs::copy(fixture_path("fixture.mp3"), &path).expect("fixture audio should copy");

        let mut tag = lofty::tag::Tag::new(lofty::tag::TagType::Id3v2);
        tag.push_picture(
            lofty::picture::Picture::unchecked(cover_png.clone())
                .pic_type(lofty::picture::PictureType::CoverFront)
                .mime_type(lofty::picture::MimeType::Png)
                .build(),
        );
        use lofty::tag::TagExt;
        tag.save_to_path(&path, lofty::config::WriteOptions::default())
            .expect("cover art should embed");

        paths.push(path.display().to_string());
    }

    let start = std::time::Instant::now();
    let result = import_songs_from_paths(&connection, &library, &paths);
    let first_import_elapsed = start.elapsed();

    assert!(
        result.failed.is_empty(),
        "unexpected failures: {:?}",
        result.failed
    );
    assert_eq!(result.imported.len(), 20);
    assert!(result.imported.iter().all(|song| song.has_cover_art));

    let artwork_dir = library.resolve("artwork");
    let mut artwork_files: Vec<_> = fs::read_dir(&artwork_dir)
        .expect("artwork dir should read")
        .filter_map(|entry| entry.ok())
        .map(|entry| entry.file_name().to_string_lossy().into_owned())
        .filter(|name| !name.starts_with('.'))
        .collect();
    artwork_files.sort();
    assert_eq!(
        artwork_files.len(),
        2,
        "shared cover art must produce one thumb/preview pair, found: {artwork_files:?}"
    );
    assert!(artwork_files.iter().any(|name| name.starts_with("thumb_")));
    assert!(artwork_files
        .iter()
        .any(|name| name.starts_with("preview_")));

    assert!(
        result
            .imported
            .iter()
            .all(|song| song.artwork_thumb_path.is_some() || song.has_cover_art),
        "every song should keep its cover art"
    );

    // Re-import: derivatives already exist on disk and validate, so generation
    // short-circuits. This must be fast and must not duplicate artwork files.
    let reimport_dir = tempfile::tempdir().expect("temp dir should create");
    let mut reimport_paths = Vec::new();
    for index in 0..20 {
        let path = reimport_dir.path().join(format!("re-{index:02}.mp3"));
        fs::copy(
            import_dir.path().join(format!("track-{index:02}.mp3")),
            &path,
        )
        .expect("tagged audio should copy");
        reimport_paths.push(path.display().to_string());
    }

    let start = std::time::Instant::now();
    let second = import_songs_from_paths(&connection, &library, &reimport_paths);
    let reimport_elapsed = start.elapsed();

    assert_eq!(second.imported.len(), 20);
    assert!(second.failed.is_empty());
    let artwork_count_after = fs::read_dir(&artwork_dir)
        .expect("artwork dir should read")
        .filter_map(|entry| entry.ok())
        .filter(|entry| !entry.file_name().to_string_lossy().starts_with('.'))
        .count();
    assert_eq!(
        artwork_count_after, 2,
        "re-import must not duplicate artwork"
    );

    eprintln!("batch import timing: first={first_import_elapsed:?} reimport={reimport_elapsed:?}");
    assert!(
        reimport_elapsed < std::time::Duration::from_secs(30),
        "re-import with existing artwork should be fast, took {reimport_elapsed:?}"
    );
}
