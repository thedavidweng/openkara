//go:build darwin

package itunes

import (
	"os"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

var itLibraryOnce struct {
	once sync.Once
	ok   bool

	poolPush func() uintptr
	poolPop  func(uintptr)

	clsNSBundle  objc.Class
	clsNSString  objc.Class
	clsITLibrary objc.Class

	selMainBundle                 objc.SEL
	selObjectForInfoDictionaryKey objc.SEL
	selStringWithUTF8String       objc.SEL
	selUTF8String                 objc.SEL
	selAlloc                      objc.SEL
	selRelease                    objc.SEL
	selInitWithAPIVersionError    objc.SEL
	selAllMediaItems              objc.SEL
	selAllPlaylists               objc.SEL
	selCount                      objc.SEL
	selObjectAtIndex              objc.SEL
	selMediaKind                  objc.SEL
	selIsDRMProtected             objc.SEL
	selLocation                   objc.SEL
	selPath                       objc.SEL
	selPersistentID               objc.SEL
	selStringValue                objc.SEL
	selTitle                      objc.SEL
	selArtist                     objc.SEL
	selName                       objc.SEL
	selAlbum                      objc.SEL
	selTotalTime                  objc.SEL
	selYear                       objc.SEL
	selBitrate                    objc.SEL
	selKind                       objc.SEL
	selIsMaster                   objc.SEL
	selIsVisible                  objc.SEL
	selDistinguishedKind          objc.SEL
	selItems                      objc.SEL
}

func loadITLibraryFramework() bool {
	itLibraryOnce.once.Do(func() {
		objcLib, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			return
		}
		if _, err := purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
			return
		}
		if _, err := purego.Dlopen("/Library/Frameworks/iTunesLibrary.framework/iTunesLibrary", purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
			return
		}
		purego.RegisterLibFunc(&itLibraryOnce.poolPush, objcLib, "objc_autoreleasePoolPush")
		purego.RegisterLibFunc(&itLibraryOnce.poolPop, objcLib, "objc_autoreleasePoolPop")

		itLibraryOnce.clsNSBundle = objc.GetClass("NSBundle")
		itLibraryOnce.clsNSString = objc.GetClass("NSString")
		itLibraryOnce.clsITLibrary = objc.GetClass("ITLibrary")
		if itLibraryOnce.clsNSBundle == 0 || itLibraryOnce.clsNSString == 0 || itLibraryOnce.clsITLibrary == 0 {
			return
		}
		itLibraryOnce.selMainBundle = objc.RegisterName("mainBundle")
		itLibraryOnce.selObjectForInfoDictionaryKey = objc.RegisterName("objectForInfoDictionaryKey:")
		itLibraryOnce.selStringWithUTF8String = objc.RegisterName("stringWithUTF8String:")
		itLibraryOnce.selUTF8String = objc.RegisterName("UTF8String")
		itLibraryOnce.selAlloc = objc.RegisterName("alloc")
		itLibraryOnce.selRelease = objc.RegisterName("release")
		itLibraryOnce.selInitWithAPIVersionError = objc.RegisterName("initWithAPIVersion:error:")
		itLibraryOnce.selAllMediaItems = objc.RegisterName("allMediaItems")
		itLibraryOnce.selAllPlaylists = objc.RegisterName("allPlaylists")
		itLibraryOnce.selCount = objc.RegisterName("count")
		itLibraryOnce.selObjectAtIndex = objc.RegisterName("objectAtIndex:")
		itLibraryOnce.selMediaKind = objc.RegisterName("mediaKind")
		itLibraryOnce.selIsDRMProtected = objc.RegisterName("isDRMProtected")
		itLibraryOnce.selLocation = objc.RegisterName("location")
		itLibraryOnce.selPath = objc.RegisterName("path")
		itLibraryOnce.selPersistentID = objc.RegisterName("persistentID")
		itLibraryOnce.selStringValue = objc.RegisterName("stringValue")
		itLibraryOnce.selTitle = objc.RegisterName("title")
		itLibraryOnce.selArtist = objc.RegisterName("artist")
		itLibraryOnce.selName = objc.RegisterName("name")
		itLibraryOnce.selAlbum = objc.RegisterName("album")
		itLibraryOnce.selTotalTime = objc.RegisterName("totalTime")
		itLibraryOnce.selYear = objc.RegisterName("year")
		itLibraryOnce.selBitrate = objc.RegisterName("bitrate")
		itLibraryOnce.selKind = objc.RegisterName("kind")
		itLibraryOnce.selIsMaster = objc.RegisterName("isMaster")
		itLibraryOnce.selIsVisible = objc.RegisterName("isVisible")
		itLibraryOnce.selDistinguishedKind = objc.RegisterName("distinguishedKind")
		itLibraryOnce.selItems = objc.RegisterName("items")
		itLibraryOnce.ok = true
	})
	return itLibraryOnce.ok
}

func makeNSString(s string) objc.ID {
	return objc.ID(itLibraryOnce.clsNSString).Send(itLibraryOnce.selStringWithUTF8String, s)
}

func nativePointer(address uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&address))
}

func goStringFromNS(id objc.ID) string {
	if id == 0 {
		return ""
	}
	ptr := uintptr(id.Send(itLibraryOnce.selUTF8String))
	if ptr == 0 {
		return ""
	}
	var length int
	for *(*byte)(nativePointer(ptr + uintptr(length))) != 0 {
		length++
		if length > 1<<20 {
			break
		}
	}
	return string(unsafe.Slice((*byte)(nativePointer(ptr)), length))
}

// loadMacOSITLibrary reads Music.app's native database through Apple's
// iTunesLibrary.framework (triggering the standard macOS Media Library
// permission prompt). It only runs when the host app bundle declares
// NSAppleMusicUsageDescription so bare dev/test binaries cannot be aborted by TCC.
func loadMacOSITLibrary() (*LocalLibrary, bool) {
	if !loadITLibraryFramework() {
		return nil, false
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := itLibraryOnce.poolPush()
	defer itLibraryOnce.poolPop(pool)

	mainBundle := objc.ID(itLibraryOnce.clsNSBundle).Send(itLibraryOnce.selMainBundle)
	if mainBundle == 0 {
		return nil, false
	}
	if mainBundle.Send(itLibraryOnce.selObjectForInfoDictionaryKey, makeNSString("NSAppleMusicUsageDescription")) == 0 {
		return nil, false
	}

	var nsErr objc.ID
	libObj := objc.ID(itLibraryOnce.clsITLibrary).Send(itLibraryOnce.selAlloc).
		Send(itLibraryOnce.selInitWithAPIVersionError, makeNSString("1.1"), uintptr(unsafe.Pointer(&nsErr)))
	if libObj == 0 {
		return nil, false
	}
	defer libObj.Send(itLibraryOnce.selRelease)

	items := libObj.Send(itLibraryOnce.selAllMediaItems)
	if items == 0 {
		return nil, false
	}
	itemCount := int(items.Send(itLibraryOnce.selCount))
	out := &LocalLibrary{}
	trackByID := make(map[string]struct{}, itemCount)
	cloudByID := make(map[string]struct{})

	for i := 0; i < itemCount; i++ {
		item := items.Send(itLibraryOnce.selObjectAtIndex, uintptr(i))
		if item == 0 {
			continue
		}
		// ITLibMediaItemMediaKindSong == 2
		if int(item.Send(itLibraryOnce.selMediaKind)) != 2 {
			continue
		}
		if byte(item.Send(itLibraryOnce.selIsDRMProtected)) != 0 {
			continue
		}
		idNum := item.Send(itLibraryOnce.selPersistentID)
		id := goStringFromNS(idNum.Send(itLibraryOnce.selStringValue))
		if id == "" {
			continue
		}
		title := strings.TrimSpace(goStringFromNS(item.Send(itLibraryOnce.selTitle)))
		if title == "" {
			continue
		}
		var artistName string
		if artist := item.Send(itLibraryOnce.selArtist); artist != 0 {
			artistName = strings.TrimSpace(goStringFromNS(artist.Send(itLibraryOnce.selName)))
		}
		var albumTitle string
		if album := item.Send(itLibraryOnce.selAlbum); album != 0 {
			albumTitle = strings.TrimSpace(goStringFromNS(album.Send(itLibraryOnce.selTitle)))
		}
		kind := goStringFromNS(item.Send(itLibraryOnce.selKind))
		tr := LocalTrack{
			ID:           id,
			PersistentID: id,
			Title:        title,
			Artist:       artistName,
			Album:        albumTitle,
			DurationMS:   uint64(item.Send(itLibraryOnce.selTotalTime)),
			Year:         uint32(item.Send(itLibraryOnce.selYear)),
			BitRate:      uint32(item.Send(itLibraryOnce.selBitrate)) * 1000,
			Kind:         kind,
		}

		locURL := item.Send(itLibraryOnce.selLocation)
		if locURL != 0 {
			filePath := goStringFromNS(locURL.Send(itLibraryOnce.selPath))
			if filePath != "" {
				if ext, ok := isUnencryptedLocalAudio(kind, filePath, false, false); ok {
					if fi, err := os.Stat(filePath); err == nil && fi.Mode().IsRegular() {
						tr.SizeBytes = uint64(fi.Size())
						tr.FilePath = filePath
						tr.Extension = ext
						out.Tracks = append(out.Tracks, tr)
						trackByID[id] = struct{}{}
						continue
					}
				}
			}
		}

		// Keep non-DRM cloud-only tracks separately so playlists (including
		// Smart Playlists) retain their full membership when an Apple account
		// is signed in, without exposing unplayable items when signed out.
		lowerKind := strings.ToLower(kind)
		if !strings.Contains(lowerKind, "protected") && !strings.Contains(lowerKind, "apple music") && !strings.Contains(lowerKind, "video") {
			out.CloudItems = append(out.CloudItems, tr)
			cloudByID[id] = struct{}{}
		}
	}

	if playlists := libObj.Send(itLibraryOnce.selAllPlaylists); playlists != 0 {
		plCount := int(playlists.Send(itLibraryOnce.selCount))
		for i := 0; i < plCount; i++ {
			pl := playlists.Send(itLibraryOnce.selObjectAtIndex, uintptr(i))
			if pl == 0 {
				continue
			}
			if byte(pl.Send(itLibraryOnce.selIsMaster)) != 0 {
				continue
			}
			// ITLibPlaylistKindFolder == 3
			if int(pl.Send(itLibraryOnce.selKind)) == 3 {
				continue
			}
			if byte(pl.Send(itLibraryOnce.selIsVisible)) == 0 {
				continue
			}
			distinguished := int(pl.Send(itLibraryOnce.selDistinguishedKind))
			// Keep user/smart playlists (0), Purchases (16), and Favourite Songs (52).
			if distinguished != 0 && distinguished != 16 && distinguished != 52 {
				continue
			}
			plName := strings.TrimSpace(goStringFromNS(pl.Send(itLibraryOnce.selName)))
			if plName == "" {
				continue
			}
			plIDNum := pl.Send(itLibraryOnce.selPersistentID)
			plID := goStringFromNS(plIDNum.Send(itLibraryOnce.selStringValue))
			if plID == "" {
				continue
			}
			plItems := pl.Send(itLibraryOnce.selItems)
			if plItems == 0 {
				continue
			}
			plItemCount := int(plItems.Send(itLibraryOnce.selCount))
			ids := make([]string, 0, plItemCount)
			for j := 0; j < plItemCount; j++ {
				t := plItems.Send(itLibraryOnce.selObjectAtIndex, uintptr(j))
				if t == 0 {
					continue
				}
				tid := goStringFromNS(t.Send(itLibraryOnce.selPersistentID).Send(itLibraryOnce.selStringValue))
				if _, ok := trackByID[tid]; ok {
					ids = append(ids, tid)
				} else if _, ok := cloudByID[tid]; ok {
					ids = append(ids, tid)
				}
			}
			if len(ids) > 0 {
				out.Playlists = append(out.Playlists, LocalPlaylist{
					ID:                plID,
					Name:              plName,
					TrackIDs:          ids,
					DistinguishedKind: distinguished,
				})
			}
		}
	}
	return out, true
}
