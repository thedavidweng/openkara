//go:build !js

package sourcehost

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"hash"
	"math/big"
	"strings"

	"github.com/MoeForge/moejs"
)

func digestHash(name string) (func() hash.Hash, error) {
	factories := map[string]func() hash.Hash{"md5": md5.New, "sha1": sha1.New, "sha256": sha256.New, "sha384": sha512.New384, "sha512": sha512.New}
	if factory, ok := factories[strings.ToLower(strings.ReplaceAll(name, "-", ""))]; ok {
		return factory, nil
	}
	return nil, errors.New("unsupported digest algorithm")
}

func digestArgs(r *moejs.Realm, args []moejs.Value, hmacInput bool) (func() hash.Hash, [][]byte, error) {
	algorithm, err := scalarString(r, args, 0)
	if err != nil {
		return nil, nil, err
	}
	factory, err := digestHash(algorithm)
	if err != nil {
		return nil, nil, err
	}
	count := 2
	if hmacInput {
		count = 3
	}
	data := make([][]byte, count-1)
	for i := range data {
		if data[i], err = bytesArg(r, args, i+1); err != nil {
			return nil, nil, err
		}
	}
	return factory, data, nil
}

func textResult(fn func([]byte) string) moejs.NativeFunc {
	return native(func(r *moejs.Realm, args []moejs.Value) (moejs.Value, error) {
		return moejs.String(fn(must(bytesArg(r, args, 0)))), nil
	})
}

func decodeTextResult(fn func(string) ([]byte, error), typeMessage string) moejs.NativeFunc {
	return native(func(r *moejs.Realm, args []moejs.Value) (moejs.Value, error) {
		data, err := fn(must(scalarString(r, args, 0)))
		if err != nil {
			panic(r.TypeError("%s", typeMessage))
		}
		return byteArrayValue(r, data)
	})
}

func (p *pluginRuntime) cryptoAPI() map[string]any {
	digest := func(hmacInput bool) moejs.NativeFunc {
		return native(func(r *moejs.Realm, args []moejs.Value) (moejs.Value, error) {
			factory, data, err := digestArgs(r, args, hmacInput)
			if err != nil {
				if hmacInput {
					panic(r.TypeError("unsupported HMAC algorithm"))
				}
				panic(err)
			}
			if hmacInput {
				h := hmac.New(factory, data[0])
				h.Write(data[1])
				return byteArrayValue(r, h.Sum(nil))
			}
			h := factory()
			h.Write(data[0])
			return byteArrayValue(r, h.Sum(nil))
		})
	}
	return map[string]any{
		"digest": digest(false), "hmac": digest(true),
		"aesEncrypt": native(func(r *moejs.Realm, args []moejs.Value) (moejs.Value, error) { return p.aesCrypto(r, args, true) }),
		"aesDecrypt": native(func(r *moejs.Realm, args []moejs.Value) (moejs.Value, error) { return p.aesCrypto(r, args, false) }),
		"rsaPublic": native(func(r *moejs.Realm, args []moejs.Value) (moejs.Value, error) {
			keyObject, data := moejs.Arg(args, 0), must(bytesArg(r, args, 1))
			var modulus, exponent []byte
			if pemValue := must(p.rt.Get(keyObject, "pem")); !pemValue.IsUndefined() && !pemValue.IsNull() {
				modulus, exponent = must2(rsaPartsFromPEM(must(scalarString(r, []moejs.Value{pemValue}, 0))))
			} else {
				modulus, _ = must2(optionalBytesProperty(p, keyObject, "modulus"))
				exponent, _ = must2(optionalBytesProperty(p, keyObject, "exponent"))
			}
			return byteArrayValue(r, must(rsaPublic(modulus, exponent, data)))
		}),
		"randomBytes": native(func(r *moejs.Realm, args []moejs.Value) (moejs.Value, error) {
			var count float64
			check(p.rt.Unmarshal(moejs.Arg(args, 0), &count))
			if count < 0 || count > 64<<10 {
				panic(r.TypeError("random byte request is too large"))
			}
			data := make([]byte, int(count))
			_, err := rand.Read(data)
			check(err)
			return byteArrayValue(r, data)
		}),
	}
}

func (p *pluginRuntime) encodingAPI() map[string]any {
	return map[string]any{
		"hexEncode": textResult(hex.EncodeToString),
		"hexDecode": decodeTextResult(hex.DecodeString, "hex text is invalid"),
		"base64Encode": native(func(r *moejs.Realm, args []moejs.Value) (moejs.Value, error) {
			data, err := bytesArg(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			urlSafe, padding := false, true
			if len(args) > 1 && !moejs.Arg(args, 1).IsUndefined() && !moejs.Arg(args, 1).IsNull() {
				if urlSafe, err = boolProperty(p, moejs.Arg(args, 1), "urlSafe", false); err == nil {
					padding, err = boolProperty(p, moejs.Arg(args, 1), "padding", true)
				}
				if err != nil {
					return moejs.Undefined(), err
				}
			}
			encoding := base64.StdEncoding
			if urlSafe {
				encoding = base64.URLEncoding
			}
			if !padding {
				encoding = encoding.WithPadding(base64.NoPadding)
			}
			return moejs.String(encoding.EncodeToString(data)), nil
		}),
		"base64Decode": decodeTextResult(decodeBase64Flexible, "base64 text is invalid"),
		"utf8Encode": native(func(r *moejs.Realm, args []moejs.Value) (moejs.Value, error) {
			text, err := scalarString(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			return byteArrayValue(r, []byte(text))
		}),
		"utf8Decode": native(func(r *moejs.Realm, args []moejs.Value) (moejs.Value, error) {
			data, err := bytesArg(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			return moejs.String(string(data)), nil
		}),
	}
}

func decodeBase64Flexible(text string) ([]byte, error) {
	encodings := []*base64.Encoding{base64.StdEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.RawURLEncoding}
	if strings.ContainsAny(text, "-_") {
		encodings = []*base64.Encoding{base64.URLEncoding, base64.RawURLEncoding, base64.StdEncoding, base64.RawStdEncoding}
	}
	var last error
	for _, encoding := range encodings {
		if data, err := encoding.DecodeString(text); err == nil {
			return data, nil
		} else {
			last = err
		}
	}
	return nil, errors.New("base64 text is invalid: " + last.Error())
}

func rsaPublic(modulus, exponent, data []byte) ([]byte, error) {
	n, e, m := new(big.Int).SetBytes(modulus), new(big.Int).SetBytes(exponent), new(big.Int).SetBytes(data)
	bits := uint(n.BitLen())
	if bits < 512 || bits > 8192 || e.Cmp(big.NewInt(3)) < 0 {
		return nil, errors.New("RSA key is unsupported")
	}
	if m.Cmp(n) >= 0 {
		return nil, errors.New("RSA input must be smaller than the modulus")
	}
	out := new(big.Int).Exp(m, e, n).Bytes()
	if length := int((bits + 7) / 8); len(out) < length {
		padded := make([]byte, length)
		copy(padded[length-len(out):], out)
		out = padded
	}
	return out, nil
}

func rsaPartsFromPEM(text string) ([]byte, []byte, error) {
	block, _ := pem.Decode([]byte(text))
	if block == nil {
		return nil, nil, errors.New("RSA public key PEM is invalid")
	}
	var key any
	var err error
	if block.Type == "RSA PUBLIC KEY" {
		key, err = x509.ParsePKCS1PublicKey(block.Bytes)
	} else {
		key, err = x509.ParsePKIXPublicKey(block.Bytes)
	}
	rsaKey, ok := key.(*rsa.PublicKey)
	if err != nil || !ok {
		return nil, nil, errors.New("RSA public key PEM is invalid")
	}
	return rsaKey.N.Bytes(), big.NewInt(int64(rsaKey.E)).Bytes(), nil
}

func pkcs7Pad(data []byte, size int) []byte {
	padding := size - len(data)%size
	return append(data, bytes.Repeat([]byte{byte(padding)}, padding)...)
}

func pkcs7Unpad(data []byte) ([]byte, error) {
	invalid := errors.New("AES input or padding is invalid")
	if len(data) == 0 {
		return nil, invalid
	}
	padding := int(data[len(data)-1])
	if padding == 0 || padding > len(data) {
		return nil, invalid
	}
	for _, b := range data[len(data)-padding:] {
		if int(b) != padding {
			return nil, invalid
		}
	}
	return data[:len(data)-padding], nil
}

func aesInput(input []byte, block cipher.Block, padding bool, stream bool) ([]byte, error) {
	if padding && !stream {
		input = pkcs7Pad(input, block.BlockSize())
	}
	if len(input)%block.BlockSize() != 0 && !stream {
		return nil, errors.New("AES input without padding must be a multiple of 16 bytes")
	}
	return input, nil
}

func (p *pluginRuntime) aesCrypto(r *moejs.Realm, args []moejs.Value, encrypt bool) (moejs.Value, error) {
	options := moejs.Arg(args, 0)
	mode := strings.ToLower(must(stringProperty(p, options, "mode")))
	key, _ := must2(optionalBytesProperty(p, options, "key"))
	iv, hasIV := must2(optionalBytesProperty(p, options, "iv"))
	aad, _ := must2(optionalBytesProperty(p, options, "aad"))
	padding := true
	if value := must(p.rt.Get(options, "padding")); !value.IsUndefined() && !value.IsNull() {
		text := must(scalarString(r, []moejs.Value{value}, 0))
		if text != "pkcs7" && text != "none" {
			panic(r.TypeError("padding must be pkcs7 or none"))
		}
		padding = text == "pkcs7"
	}
	input := must(bytesArg(r, args, 1))
	if len(key) != 16 && len(key) != 24 && len(key) != 32 {
		panic(r.TypeError("AES key must be 16, 24 or 32 bytes"))
	}
	block := must(aes.NewCipher(key))
	stream := mode == "ctr" || mode == "gcm"
	if encrypt {
		input = must(aesInput(input, block, padding, stream))
	} else if len(input)%block.BlockSize() != 0 && !stream {
		panic(errors.New("AES input or padding is invalid"))
	}
	requireIV := func(size int) {
		if !hasIV || len(iv) != size {
			panic(r.TypeError("AES IV has the wrong length for this mode"))
		}
	}
	var output []byte
	switch mode {
	case "cbc":
		requireIV(block.BlockSize())
		output = make([]byte, len(input))
		if encrypt {
			cipher.NewCBCEncrypter(block, iv).CryptBlocks(output, input)
		} else {
			cipher.NewCBCDecrypter(block, iv).CryptBlocks(output, input)
		}
	case "ctr":
		requireIV(block.BlockSize())
		output = make([]byte, len(input))
		cipher.NewCTR(block, iv).XORKeyStream(output, input)
	case "gcm":
		if len(key) != 16 && len(key) != 32 {
			panic(errors.New("AES-GCM key must be 16 or 32 bytes"))
		}
		gcm := must(cipher.NewGCM(block))
		requireIV(gcm.NonceSize())
		if encrypt {
			output = gcm.Seal(nil, iv, input, aad)
		} else {
			output = must(gcm.Open(nil, iv, input, aad))
		}
	case "ecb":
		if hasIV {
			panic(errors.New("AES-ECB takes no IV"))
		}
		output = make([]byte, len(input))
		for offset := 0; offset < len(input); offset += block.BlockSize() {
			if encrypt {
				block.Encrypt(output[offset:offset+block.BlockSize()], input[offset:offset+block.BlockSize()])
			} else {
				block.Decrypt(output[offset:offset+block.BlockSize()], input[offset:offset+block.BlockSize()])
			}
		}
	default:
		panic(r.TypeError("unsupported AES mode"))
	}
	if !encrypt && padding && (mode == "cbc" || mode == "ecb") {
		output = must(pkcs7Unpad(output))
	}
	return byteArrayValue(r, output)
}
