package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

/**
 * EncryptedContentHashPrefix 标记密文行的去重标识。
 * 该值由加密库密钥派生的 HMAC 生成，带前缀后不会与明文 SHA-256 混淆，也无法被离线猜测验证。
 */
const EncryptedContentHashPrefix = "enc:"

/**
 * ComputeContentHash 按内容类型与关键载荷计算稳定的 SHA-256 十六进制去重摘要。
 * 放在领域层是因为剪贴板采集与私密分组还原必须得到同一个值，否则还原后的条目无法再次去重。
 * @param contentType 归类后的内容类型。
 * @param text 纯文本内容。
 * @param richHTML HTML 富文本内容。
 * @param imagePNG PNG 图像字节流。
 * @param fileURLs 文件路径列表。
 * @returns 64 位小写十六进制 SHA-256 哈希字符串。
 */
func ComputeContentHash(contentType ContentType, text, richHTML string, imagePNG []byte, fileURLs []string) string {
	h := sha256.New()
	switch contentType {
	case ContentTypeImage:
		h.Write([]byte("image:"))
		h.Write(imagePNG)
	case ContentTypeFile, ContentTypeFolder:
		h.Write([]byte("files:"))
		h.Write([]byte(strings.Join(fileURLs, "\n")))
	case ContentTypeRichText:
		h.Write([]byte("richtext:"))
		h.Write([]byte(text))
		h.Write([]byte{0})
		h.Write([]byte(richHTML))
	default:
		h.Write([]byte("text:"))
		h.Write([]byte(text))
	}
	return hex.EncodeToString(h.Sum(nil))
}
