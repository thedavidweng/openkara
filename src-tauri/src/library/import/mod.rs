mod cover;
mod expand;
mod ingest;
mod preview;
mod types;

pub use cover::{extract_embedded_cover_art_from_connection, set_cover_art};
pub use expand::collect_expandable_import_paths;
pub use preview::{display_audio_format, inspect_import_candidate};
pub use types::{
    DeleteSongsFailure, DeleteSongsResult, ExpandedImportPaths, ExtractEmbeddedCoverArtFailure,
    ExtractEmbeddedCoverArtResult, ImportCandidateDetails, ImportSongsOptions, SongProperties,
};

use crate::{
    cache,
    commands::error::{database_error, CommandError},
    library::{artwork, error::LibraryError, ImportFailure, ImportSongsResult, Song},
    library_root::LibraryRoot,
};
use rusqlite::Connection;
use std::collections::HashSet;

use expand::{build_selected_cdg_lookup, classify_import_paths};
use ingest::{build_and_store_media_g_zip, build_and_store_song, try_extract_embedded_lyrics};
use rayon::prelude::*;

/// Memoized artwork derivative generation shared across one import batch.
/// Tracks in a batch often embed byte-identical cover art; keying generation
/// on the cover digest means the expensive decode/resize/encode runs once per
/// distinct cover instead of once per track.
type ArtworkPaths = (Option<String>, Option<String>);

/// Batch-scoped memo for artwork derivative generation. `results` caches the
/// paths per cover digest; `inflight` holds one mutex per digest so workers
/// that arrive while the first cover is still being encoded wait for its
/// result instead of duplicating the resize/encode.
#[derive(Default)]
struct ArtworkMemo {
    results: std::sync::Mutex<std::collections::HashMap<String, ArtworkPaths>>,
    inflight:
        std::sync::Mutex<std::collections::HashMap<String, std::sync::Arc<std::sync::Mutex<()>>>>,
}

fn generate_artwork_memoized(
    library: &LibraryRoot,
    cover_art: &Option<Vec<u8>>,
    memo: &ArtworkMemo,
) -> ArtworkPaths {
    let Some(bytes) = cover_art.as_deref() else {
        return (None, None);
    };
    let digest = artwork::cover_sha256(bytes);
    if let Some(paths) = memo
        .results
        .lock()
        .unwrap_or_else(|poisoned| poisoned.into_inner())
        .get(&digest)
    {
        return paths.clone();
    }
    let digest_lock = {
        let mut inflight = memo
            .inflight
            .lock()
            .unwrap_or_else(|poisoned| poisoned.into_inner());
        std::sync::Arc::clone(
            inflight
                .entry(digest.clone())
                .or_insert_with(|| std::sync::Arc::new(std::sync::Mutex::new(()))),
        )
    };
    let _guard = digest_lock
        .lock()
        .unwrap_or_else(|poisoned| poisoned.into_inner());
    // Double-checked: a worker that waited on the digest lock must not
    // regenerate what the first worker already produced.
    if let Some(paths) = memo
        .results
        .lock()
        .unwrap_or_else(|poisoned| poisoned.into_inner())
        .get(&digest)
    {
        return paths.clone();
    }
    let paths = ingest::try_generate_artwork_derivatives(library, cover_art);
    memo.results
        .lock()
        .unwrap_or_else(|poisoned| poisoned.into_inner())
        .insert(digest, paths.clone());
    paths
}

fn persist_artwork_derivatives_after_upsert(
    connection: &Connection,
    library: &LibraryRoot,
    song: &Song,
    thumb_path: Option<String>,
    preview_path: Option<String>,
) {
    let old_paths = match cache::get_artwork_record(connection, &song.hash) {
        Ok(Some(record)) => [record.artwork_thumb_path, record.artwork_preview_path]
            .into_iter()
            .flatten()
            .collect::<Vec<_>>(),
        Ok(None) => Vec::new(),
        Err(error) => {
            tracing::warn!(
                "failed to read existing artwork derivative paths for {}: {error}",
                song.hash
            );
            Vec::new()
        }
    };
    if let Err(error) = cache::update_artwork_derivative_paths(
        connection,
        &song.hash,
        thumb_path.as_deref(),
        preview_path.as_deref(),
    ) {
        for path in [&thumb_path, &preview_path].into_iter().flatten() {
            let _ = artwork::delete_artwork_derivative_if_unreferenced(connection, library, path);
        }
        tracing::warn!(
            "failed to persist artwork derivative paths for {}: {error}",
            song.hash
        );
        return;
    }

    let mut seen = HashSet::new();
    for old_path in old_paths {
        if !seen.insert(old_path.clone())
            || thumb_path.as_deref() == Some(old_path.as_str())
            || preview_path.as_deref() == Some(old_path.as_str())
        {
            continue;
        }
        let _ = artwork::delete_artwork_derivative_if_unreferenced(connection, library, &old_path);
    }
}

pub fn import_songs_from_paths(
    connection: &Connection,
    library: &LibraryRoot,
    paths: &[String],
) -> ImportSongsResult {
    import_songs_from_paths_with_options(connection, library, paths, &ImportSongsOptions::default())
}

pub fn import_songs_from_paths_with_options(
    connection: &Connection,
    library: &LibraryRoot,
    paths: &[String],
    options: &ImportSongsOptions,
) -> ImportSongsResult {
    let mut imported = Vec::new();
    let mut failed = Vec::new();
    let classified = classify_import_paths(paths);
    let selected_cdg_by_stem = build_selected_cdg_lookup(&classified.cdg_paths);

    // Phase 1: Read metadata, copy media files, prepare ZIPs, and generate
    // artwork derivatives in parallel (I/O and CPU bound, no database access).
    // Artwork generation is content-addressed and atomic, so concurrent
    // generation of a shared cover is race-safe; the memo makes it run once.
    // Phase 2: Insert into database sequentially inside one transaction
    // (SQLite single-writer), with a savepoint per song so one failure never
    // aborts the rest of the batch.
    let artwork_memo = ArtworkMemo::default();
    let prepared: Vec<_> = classified
        .audio_paths
        .par_iter()
        .map(|audio_path| {
            let result = build_and_store_song(
                audio_path,
                library,
                &selected_cdg_by_stem,
                &options.explicit_cdg_by_audio_path,
                &options.skip_cdg_for_audio_paths,
                &mut HashSet::<std::path::PathBuf>::new(),
            );
            let artwork_paths = match &result {
                Ok(build_result) => {
                    generate_artwork_memoized(library, &build_result.song.cover_art, &artwork_memo)
                }
                Err(_) => (None, None),
            };
            (audio_path, result, artwork_paths)
        })
        .collect();

    let prepared_zips: Vec<_> = classified
        .zip_paths
        .par_iter()
        .map(|zip_path| {
            let result = build_and_store_media_g_zip(zip_path, library);
            let artwork_paths = match &result {
                Ok(song) => generate_artwork_memoized(library, &song.cover_art, &artwork_memo),
                Err(_) => (None, None),
            };
            (zip_path, result, artwork_paths)
        })
        .collect();

    // Collect the successfully prepared songs; media-read failures are
    // final and do not depend on the database phase.
    let mut consumed_cdg_paths = HashSet::new();
    let mut songs_to_persist: Vec<(Song, &std::path::Path, ArtworkPaths)> = Vec::new();

    for (audio_path, result, artwork_paths) in prepared {
        match result {
            Ok(build_result) => {
                if let Some(cdg_source) = build_result.consumed_cdg_source {
                    consumed_cdg_paths.insert(cdg_source);
                }
                songs_to_persist.push((build_result.song, audio_path, artwork_paths));
            }
            Err(error) => failed.push(ImportFailure {
                path: audio_path.display().to_string(),
                error: CommandError::from(LibraryError::MediaReadFailed(error.to_string())),
            }),
        }
    }

    for (zip_path, result, artwork_paths) in prepared_zips {
        match result {
            Ok(song) => songs_to_persist.push((song, zip_path, artwork_paths)),
            Err(error) => failed.push(ImportFailure {
                path: zip_path.display().to_string(),
                error: CommandError::from(LibraryError::MediaReadFailed(error.to_string())),
            }),
        }
    }

    // One outer transaction turns the per-statement fsync/commit overhead of
    // the batch into a single commit. When the caller already runs inside a
    // transaction (or BEGIN fails), the import falls back to autocommit writes
    // with identical per-song error isolation semantics.
    let media_failure_count = failed.len();

    let persist_pass =
        |in_transaction: bool, imported: &mut Vec<Song>, failed: &mut Vec<ImportFailure>| {
            for (song, source_path, artwork_paths) in &songs_to_persist {
                if in_transaction {
                    let _ = connection.execute_batch("SAVEPOINT import_song;");
                }
                let outcome = match cache::upsert_song(connection, song) {
                    Ok(()) => {
                        persist_artwork_derivatives_after_upsert(
                            connection,
                            library,
                            song,
                            artwork_paths.0.clone(),
                            artwork_paths.1.clone(),
                        );
                        try_extract_embedded_lyrics(connection, song, library);
                        Ok(())
                    }
                    Err(error) => Err(error),
                };
                match outcome {
                    Ok(()) => {
                        if in_transaction {
                            let _ = connection.execute_batch("RELEASE SAVEPOINT import_song;");
                        }
                        imported.push(song.clone());
                    }
                    Err(error) => {
                        if in_transaction {
                            let _ = connection.execute_batch(
                                "ROLLBACK TO SAVEPOINT import_song; RELEASE SAVEPOINT import_song;",
                            );
                        }
                        failed.push(ImportFailure {
                            path: source_path.display().to_string(),
                            error: database_error(error.to_string()),
                        });
                    }
                }
            }
        };

    let in_transaction =
        connection.is_autocommit() && connection.execute_batch("BEGIN IMMEDIATE;").is_ok();

    if in_transaction {
        persist_pass(true, &mut imported, &mut failed);
        if let Err(error) = connection.execute_batch("COMMIT;") {
            // The commit failing rolls back every per-song write, so results
            // recorded during the pass no longer match the database. Retry
            // the whole batch in autocommit mode, where each statement
            // commits independently and the results are accurate.
            tracing::warn!(
                "failed to commit import batch transaction, retrying without it: {error}"
            );
            let _ = connection.execute_batch("ROLLBACK;");
            imported.clear();
            failed.truncate(media_failure_count);
            persist_pass(false, &mut imported, &mut failed);
        }
    } else {
        persist_pass(false, &mut imported, &mut failed);
    }

    for cdg_path in &classified.cdg_paths {
        if consumed_cdg_paths.contains(cdg_path) {
            continue;
        }

        failed.push(ImportFailure {
            path: cdg_path.display().to_string(),
            error: CommandError::from(LibraryError::Internal(format!(
                "standalone .cdg file {} does not have a matching audio track",
                cdg_path.display()
            ))),
        });
    }

    ImportSongsResult { imported, failed }
}

pub fn get_library_from_connection(connection: &Connection) -> rusqlite::Result<Vec<Song>> {
    cache::list_songs(connection)
}

#[cfg(test)]
mod tests {
    use super::expand::collect_expandable_import_paths;
    use std::fs;
    use tempfile::TempDir;

    fn write_file(path: &std::path::Path) {
        if let Some(parent) = path.parent() {
            fs::create_dir_all(parent).expect("failed to create test directory");
        }
        fs::write(path, b"test").expect("failed to write test file");
    }

    #[test]
    fn expands_importable_files_recursively() {
        let tempdir = TempDir::new().expect("failed to create tempdir");
        let root = tempdir.path();

        write_file(&root.join("one.mp3"));
        write_file(&root.join("two.lrc"));
        write_file(&root.join("three.cdg"));
        write_file(&root.join("nested/four.zip"));
        write_file(&root.join("nested/deeper/five.flac"));
        write_file(&root.join("nested/deeper/too/deep/hidden.mp3"));

        let result = collect_expandable_import_paths(&[root.display().to_string()]);

        assert_eq!(result.song_count, 3);
        assert!(result.paths.iter().any(|path| path.ends_with("one.mp3")));
        assert!(result.paths.iter().any(|path| path.ends_with("two.lrc")));
        assert!(result.paths.iter().any(|path| path.ends_with("three.cdg")));
        assert!(result
            .paths
            .iter()
            .any(|path| path.ends_with("nested/four.zip")));
        assert!(result
            .paths
            .iter()
            .any(|path| path.ends_with("nested/deeper/five.flac")));
        assert!(!result
            .paths
            .iter()
            .any(|path| path.ends_with("nested/deeper/too/deep/hidden.mp3")));
    }

    #[test]
    fn caps_recursive_import_scanning_depth() {
        let tempdir = TempDir::new().expect("failed to create tempdir");
        let root = tempdir.path();

        write_file(&root.join("level-0.mp3"));
        write_file(&root.join("level-1/level-1.mp3"));
        write_file(&root.join("level-1/level-2/level-2.mp3"));
        write_file(&root.join("level-1/level-2/level-3/level-3.mp3"));
        write_file(&root.join("level-1/level-2/level-3/level-4/level-5/level-5.mp3"));

        let result = collect_expandable_import_paths(&[root.join("level-1").display().to_string()]);

        assert_eq!(result.song_count, 3);
        assert!(result
            .paths
            .iter()
            .any(|path| path.ends_with("level-1/level-1.mp3")));
        assert!(result
            .paths
            .iter()
            .any(|path| path.ends_with("level-1/level-2/level-2.mp3")));
        assert!(result
            .paths
            .iter()
            .any(|path| path.ends_with("level-1/level-2/level-3/level-3.mp3")));
        assert!(!result
            .paths
            .iter()
            .any(|path| path.ends_with("level-1/level-2/level-3/level-4/level-5/level-5.mp3")));
    }
}
