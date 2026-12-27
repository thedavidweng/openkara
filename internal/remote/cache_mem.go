package remote

import (
	"container/list"
	"errors"
	"io"
	"os"
	"time"
)

type memBlockKey struct {
	entryKey   string
	blockStart uint64
}

type memBlock struct {
	data []byte
	elem *list.Element
}

type pooledCacheFile struct {
	key       string
	file      *os.File
	refs      int
	idleElem  *list.Element
	evicted   bool
	transient bool
}

func (c *MediaCache) ensureFile(entry *cacheEntry) (*os.File, error) {
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(c.dataPath(entry.Key), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	info, statErr := file.Stat()
	if statErr == nil && entry.Size != 0 && uint64(info.Size()) != entry.Size {
		statErr = file.Truncate(int64(entry.Size))
	}
	if statErr != nil {
		_ = file.Close()
		return nil, statErr
	}
	return file, nil
}

func (c *MediaCache) evictFilePoolLocked() {
	for len(c.fdPool) > pooledFileLimit {
		elem := c.fdIdle.Back()
		if elem == nil {
			return
		}
		key, _ := elem.Value.(string)
		pf := c.fdPool[key]
		if pf == nil || pf.idleElem != elem || pf.refs != 0 {
			c.fdIdle.Remove(elem)
			continue
		}
		c.closePooledFileLocked(pf)
	}
}

func (c *MediaCache) closePooledFileLocked(pf *pooledCacheFile) {
	if pf.idleElem != nil {
		c.fdIdle.Remove(pf.idleElem)
		pf.idleElem = nil
	}
	if pf.refs == 0 {
		delete(c.fdPool, pf.key)
		_ = pf.file.Close()
		return
	}
	pf.evicted = true
}

func (c *MediaCache) acquireFileLocked(entry *cacheEntry) (*pooledCacheFile, error) {
	if pf := c.fdPool[entry.Key]; pf != nil {
		if !pf.evicted {
			pf.refs++
			if pf.idleElem != nil {
				c.fdIdle.Remove(pf.idleElem)
				pf.idleElem = nil
			}
			return pf, nil
		}
		file, err := c.ensureFile(entry)
		if err != nil {
			return nil, err
		}
		return &pooledCacheFile{key: entry.Key, file: file, refs: 1, transient: true}, nil
	}
	file, err := c.ensureFile(entry)
	if err != nil {
		return nil, err
	}
	c.evictFilePoolLocked()
	if len(c.fdPool) >= pooledFileLimit {
		return &pooledCacheFile{key: entry.Key, file: file, refs: 1, transient: true}, nil
	}
	pf := &pooledCacheFile{key: entry.Key, file: file, refs: 1}
	c.fdPool[entry.Key] = pf
	return pf, nil
}

func (c *MediaCache) releasePooledFile(pf *pooledCacheFile) {
	if pf.transient {
		_ = pf.file.Close()
		return
	}
	c.mu.Lock()
	pf.refs--
	if pf.refs == 0 {
		if pf.evicted {
			delete(c.fdPool, pf.key)
			_ = pf.file.Close()
		} else if pf.idleElem == nil {
			pf.idleElem = c.fdIdle.PushFront(pf.key)
			c.evictFilePoolLocked()
		}
	}
	c.mu.Unlock()
}

func (c *MediaCache) evictFileLocked(key string) {
	if pf := c.fdPool[key]; pf != nil {
		c.closePooledFileLocked(pf)
	}
}

func (c *MediaCache) closeAllFilesLocked() {
	files := make([]*pooledCacheFile, 0, len(c.fdPool))
	for _, pf := range c.fdPool {
		files = append(files, pf)
	}
	for _, pf := range files {
		c.closePooledFileLocked(pf)
	}
}

func (c *MediaCache) putMemBlockOwned(key memBlockKey, data []byte) {
	if len(data) == 0 {
		return
	}
	c.memMu.Lock()
	if block := c.memBlocks[key]; block != nil {
		c.memBytes -= min(c.memBytes, uint64(len(block.data)))
		c.memBytes += uint64(len(data))
		block.data = data
		c.memLRU.MoveToFront(block.elem)
	} else {
		elem := c.memLRU.PushFront(key)
		c.memBlocks[key] = &memBlock{data: data, elem: elem}
		c.memBytes += uint64(len(data))
	}
	for c.memBytes > memoryCacheBytesLimit && c.memLRU.Len() != 0 {
		elem := c.memLRU.Back()
		oldKey, _ := elem.Value.(memBlockKey)
		old := c.memBlocks[oldKey]
		if old != nil {
			c.memBytes -= min(c.memBytes, uint64(len(old.data)))
			delete(c.memBlocks, oldKey)
		}
		c.memLRU.Remove(elem)
	}
	c.memMu.Unlock()
}

func (c *MediaCache) putMemBlock(key memBlockKey, data []byte) {
	c.putMemBlockOwned(key, append([]byte(nil), data...))
}

func (c *MediaCache) removeMemBlocksForEntry(entryKey string) {
	c.memMu.Lock()
	for key, block := range c.memBlocks {
		if key.entryKey == entryKey {
			c.memBytes -= min(c.memBytes, uint64(len(block.data)))
			c.memLRU.Remove(block.elem)
			delete(c.memBlocks, key)
		}
	}
	c.memMu.Unlock()
}

func (c *MediaCache) readMemBlocksInto(key string, offset, size uint64, dst []byte) bool {
	if len(dst) == 0 {
		return true
	}
	end := offset + uint64(len(dst))
	c.memMu.Lock()
	defer c.memMu.Unlock()
	for pos := offset; pos < end; {
		blockStart := pos / cacheBlock * cacheBlock
		blockEnd := blockStart + cacheBlock
		if size != 0 && blockEnd > size {
			blockEnd = size
		}
		copyEnd := min(end, blockEnd)
		if copyEnd <= pos {
			return false
		}
		block := c.memBlocks[memBlockKey{entryKey: key, blockStart: blockStart}]
		if block == nil {
			return false
		}
		inside := pos - blockStart
		need := copyEnd - pos
		if uint64(len(block.data)) < inside+need {
			return false
		}
		copy(dst[int(pos-offset):int(copyEnd-offset)], block.data[int(inside):int(inside+need)])
		c.memLRU.MoveToFront(block.elem)
		pos = copyEnd
	}
	return true
}

func (c *MediaCache) touchEntry(key string) {
	if !c.mu.TryLock() {
		return
	}
	if entry := c.index.Entries[key]; entry != nil {
		entry.LastAccessMS = time.Now().UnixMilli()
	}
	c.mu.Unlock()
}

func readCacheFileAt(file *os.File, dst []byte, offset uint64) error {
	if len(dst) == 0 {
		return nil
	}
	n, err := file.ReadAt(dst, int64(offset))
	if err != nil && !(errors.Is(err, io.EOF) && n == len(dst)) {
		return err
	}
	if n != len(dst) {
		return io.ErrUnexpectedEOF
	}
	return nil
}

func (c *MediaCache) readDiskBlocksInto(key string, offset uint64, dst []byte) (bool, error) {
	length := uint64(len(dst))
	c.mu.Lock()
	entry := c.index.Entries[key]
	if entry == nil || !rangeCovered(entry.Ranges, offset, length) {
		c.mu.Unlock()
		return false, nil
	}
	readEnd := offset + length
	spanStart := offset / cacheBlock * cacheBlock
	spanEnd := (readEnd + cacheBlock - 1) / cacheBlock * cacheBlock
	if entry.Size != 0 && spanEnd > entry.Size {
		spanEnd = entry.Size
	}
	aligned := spanEnd > spanStart && rangeCovered(entry.Ranges, spanStart, spanEnd-spanStart)
	pf, err := c.acquireFileLocked(entry)
	c.mu.Unlock()
	if err != nil {
		return true, err
	}
	readErr := readCacheFileAt(pf.file, dst, offset)
	var blocks [][]byte
	if readErr == nil && aligned {
		blocks = make([][]byte, 0, (spanEnd-spanStart+cacheBlock-1)/cacheBlock)
		for blockStart := spanStart; blockStart < spanEnd; blockStart += cacheBlock {
			blockEnd := min(blockStart+cacheBlock, spanEnd)
			data := make([]byte, int(blockEnd-blockStart))
			copyStart := max(blockStart, offset)
			copyEnd := min(blockEnd, readEnd)
			if copyStart < copyEnd {
				copy(data[int(copyStart-blockStart):int(copyEnd-blockStart)], dst[int(copyStart-offset):int(copyEnd-offset)])
			}
			if blockStart < copyStart {
				readErr = readCacheFileAt(pf.file, data[:int(copyStart-blockStart)], blockStart)
			}
			if readErr == nil && copyEnd < blockEnd {
				readErr = readCacheFileAt(pf.file, data[int(copyEnd-blockStart):], copyEnd)
			}
			if readErr != nil {
				break
			}
			blocks = append(blocks, data)
		}
	}
	c.releasePooledFile(pf)
	if readErr != nil {
		return true, readErr
	}
	for i := range blocks {
		c.putMemBlockOwned(memBlockKey{entryKey: key, blockStart: spanStart + uint64(i)*cacheBlock}, blocks[i])
	}
	c.touchEntry(key)
	return true, nil
}
