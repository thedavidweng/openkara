// Drop-in for kuromoji's NodeDictionaryLoader that synchronously reads the
// gunzipped dictionary through the host-provided __kuromojiDictFile(name)
// hook (the Go host embeds the dictionary), replacing node:fs/zlib so the
// engine runs outside Node. Copied over the package's loader before bundling;
// the loading order and typed-array views mirror DictionaryLoader exactly.
"use strict";

var DynamicDictionaries = require("../dict/DynamicDictionaries");

function EmbeddedDictionaryLoader(dic_path) {
    this.dic = new DynamicDictionaries();
    this.dic_path = dic_path;
}

function readGunzipped(filename) {
    var view = globalThis.__kuromojiDictFile(filename);
    if (view == null) {
        throw new Error("missing embedded kuromoji dictionary file " + filename);
    }
    return view.buffer ? view.buffer : view;
}

EmbeddedDictionaryLoader.prototype.loadArrayBuffer = function (file, callback) {
    try {
        callback(null, readGunzipped(file));
    } catch (error) {
        callback(error, null);
    }
};

EmbeddedDictionaryLoader.prototype.load = function (load_callback) {
    var dic = this.dic;
    try {
        dic.loadTrie(
            new Int32Array(readGunzipped("base.dat.gz")),
            new Int32Array(readGunzipped("check.dat.gz")),
        );
        dic.loadTokenInfoDictionaries(
            new Uint8Array(readGunzipped("tid.dat.gz")),
            new Uint8Array(readGunzipped("tid_pos.dat.gz")),
            new Uint8Array(readGunzipped("tid_map.dat.gz")),
        );
        dic.loadConnectionCosts(new Int16Array(readGunzipped("cc.dat.gz")));
        dic.loadUnknownDictionaries(
            new Uint8Array(readGunzipped("unk.dat.gz")),
            new Uint8Array(readGunzipped("unk_pos.dat.gz")),
            new Uint8Array(readGunzipped("unk_map.dat.gz")),
            new Uint8Array(readGunzipped("unk_char.dat.gz")),
            new Uint32Array(readGunzipped("unk_compat.dat.gz")),
            new Uint8Array(readGunzipped("unk_invoke.dat.gz")),
        );
    } catch (error) {
        load_callback(error, null);
        return;
    }
    load_callback(null, dic);
};

module.exports = EmbeddedDictionaryLoader;
