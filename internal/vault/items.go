package vault

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

const (
	/** mediaRoleOriginal 为原图在媒体 AAD 中的角色标识。 */
	mediaRoleOriginal = "original"
	/** mediaRoleThumb 为缩略图在媒体 AAD 中的角色标识。 */
	mediaRoleThumb = "thumb"
)

/**
 * EncryptClipItem 把单条剪贴板条目加密移入已解锁的私密分组，语义见 EncryptClipItems。
 * 成功后 item 被改写为落盘后的密文形态（明文字段清空、媒体路径指向 .enc）。
 */
func (s *VaultService) EncryptClipItem(ctx context.Context, pinboardID int64, item *domain.ClipItem) error {
	_, err := s.EncryptClipItems(ctx, pinboardID, []*domain.ClipItem{item})
	return err
}

/**
 * EncryptClipItems 依次把条目加密移入已解锁的私密分组，支持新条目、明文历史、组内条目编辑后重存，
 * 以及从另一个同样已解锁的私密分组转入。
 *
 * 单条顺序为：写入并同步密文媒体，提交数据库并在同一事务内登记待删除的明文媒体。
 * 整批提交后统一清理：先把提交同步到磁盘，再删除明文文件、重写数据库文件与升级备份。
 * 提交之前失败会清理新写的密文并保留全部明文，提交之后失败或崩溃只影响清理，登记会留到下次重试或启动。
 * 批量移动应一次传入全部条目，避免反复重写数据库文件。
 * @returns 已成功加密的条数。domain.ErrPlaintextResidue 表示加密已完成但清理未完成。
 */
func (s *VaultService) EncryptClipItems(ctx context.Context, pinboardID int64, items []*domain.ClipItem) (int, error) {
	if s.repo == nil {
		return 0, fmt.Errorf("%w: nil vault repository", domain.ErrInvalidArgument)
	}
	for _, item := range items {
		if item == nil {
			return 0, fmt.Errorf("%w: nil clip item", domain.ErrInvalidArgument)
		}
	}
	defer s.flushLockNotices()
	s.opMu.Lock()
	defer s.opMu.Unlock()

	var (
		done         int
		hadPlaintext bool
		released     []string
		opErr        error
		residueErr   error
	)
	for _, item := range items {
		res, err := s.sealOne(ctx, pinboardID, item)
		if err != nil {
			opErr = err
			break
		}
		done++
		hadPlaintext = hadPlaintext || res.HadPlaintext
		released = append(released, res.ReleasedMedia...)
	}
	if hadPlaintext {
		// 明文行已经提交为密文，调用方取消请求也不能跳过残留清理。
		if err := s.repo.PurgePlaintextResidue(context.WithoutCancel(ctx)); err != nil {
			residueErr = fmt.Errorf("%w: %w", domain.ErrPlaintextResidue, err)
		}
	} else if len(released) > 0 {
		// 组内编辑与跨分组转入只会留下旧密文，删除失败不涉及明文，登记会在下次启动时补清。
		_ = s.repo.SettleMedia(context.WithoutCancel(ctx), released)
	}
	return done, errors.Join(opErr, residueErr)
}

/**
 * PurgePlaintextResidue 重新执行一次磁盘残留清理，用于加密接口返回 domain.ErrPlaintextResidue 后重试。
 * 未删除的媒体文件、升级备份与数据库残留都会再次处理，全部完成才返回 nil。
 */
func (s *VaultService) PurgePlaintextResidue(ctx context.Context) error {
	if s.repo == nil {
		return fmt.Errorf("%w: nil vault repository", domain.ErrInvalidArgument)
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	return s.repo.PurgePlaintextResidue(ctx)
}

/**
 * sealOne 加密单条条目并提交。调用方必须持有 opMu。
 */
func (s *VaultService) sealOne(ctx context.Context, pinboardID int64, item *domain.ClipItem) (domain.SealResult, error) {
	vaultID, dek, err := s.copySessionDEK(pinboardID)
	if err != nil {
		return domain.SealResult{}, err
	}
	defer ZeroBytes(dek)

	working := *item
	var (
		prev       *domain.ClipItem
		prevBody   encryptedClipBody
		srcVaultID int64
		srcDEK     []byte
	)
	if working.ID > 0 {
		if prev, err = s.repo.GetClipItem(ctx, working.ID); err != nil {
			return domain.SealResult{}, err
		}
		if prev.IsEncrypted {
			if prev.PinboardID == nil {
				return domain.SealResult{}, domain.ErrVaultLocked
			}
			if srcVaultID, srcDEK, err = s.copySessionDEK(*prev.PinboardID); err != nil {
				return domain.SealResult{}, err
			}
			defer ZeroBytes(srcDEK)
			if prevBody, err = openBody(srcDEK, srcVaultID, *prev); err != nil {
				return domain.SealResult{}, err
			}
			reconcileEncryptedSource(&working, *prev, prevBody)
		} else {
			reconcilePlainSource(&working, *prev)
		}
	} else if working.MediaEncrypted {
		return domain.SealResult{}, fmt.Errorf("%w: new item must not carry encrypted media", domain.ErrInvalidArgument)
	}

	body := encryptedClipBody{
		Title:       working.Title,
		ContentText: working.ContentText,
		RichHTML:    working.RichHTML,
		OCRText:     working.OCRText,
		ContentHash: working.ContentHash,
	}
	if strings.TrimSpace(body.ContentHash) == "" {
		return domain.SealResult{}, fmt.Errorf("%w: empty content hash", domain.ErrInvalidArgument)
	}
	sealedHash, err := SealContentHash(dek, body.ContentHash)
	if err != nil {
		return domain.SealResult{}, err
	}

	pid := pinboardID
	working.PinboardID = &pid
	var created []string

	seal := func(itemID int64) error {
		mediaKey, err := DeriveSubkey(dek, hkdfInfoMedia)
		if err != nil {
			return err
		}
		defer ZeroBytes(mediaKey)

		sealMedia := func(path, role, prevPath, prevName string) (string, string, error) {
			path = strings.TrimSpace(path)
			if path == "" {
				return "", "", nil
			}
			var plain []byte
			name := filepath.Base(path)
			if prev != nil && prev.MediaEncrypted && path == prevPath {
				if srcVaultID == vaultID {
					return path, prevName, nil
				}
				// 转入另一个分组时密钥与 AAD 都变了，必须解密后重新加密。
				name = prevName
				if plain, err = openMedia(srcDEK, srcVaultID, itemID, role, path); err != nil {
					return "", "", err
				}
			} else if plain, err = os.ReadFile(path); err != nil {
				if role == mediaRoleThumb && errors.Is(err, os.ErrNotExist) {
					return "", "", nil
				}
				return "", "", fmt.Errorf("vault: read plain media: %w", err)
			}
			defer ZeroBytes(plain)
			encPath, err := encryptMediaToFile(mediaKey, plain, filepath.Dir(path), vaultMediaAAD(vaultID, itemID, role))
			if err != nil {
				return "", "", err
			}
			created = append(created, encPath)
			return encPath, name, nil
		}

		var prevOriginal, prevThumb string
		if prev != nil {
			prevOriginal, prevThumb = strings.TrimSpace(prev.MediaOriginalPath), strings.TrimSpace(prev.MediaThumbPath)
		}
		if working.MediaOriginalPath, body.MediaOriginalName, err = sealMedia(
			working.MediaOriginalPath, mediaRoleOriginal, prevOriginal, prevBody.MediaOriginalName); err != nil {
			return err
		}
		if working.MediaThumbPath, body.MediaThumbName, err = sealMedia(
			working.MediaThumbPath, mediaRoleThumb, prevThumb, prevBody.MediaThumbName); err != nil {
			return err
		}
		working.MediaEncrypted = working.MediaOriginalPath != "" || working.MediaThumbPath != ""
		working.ContentHash = sealedHash
		working.EncryptedPayload, err = sealBody(dek, vaultID, itemID, body)
		return err
	}

	res, err := s.repo.SealClip(ctx, &working, seal)
	if err != nil {
		_ = removeFiles(created)
		return domain.SealResult{}, err
	}
	*item = working
	return res, nil
}

/**
 * reconcilePlainSource 用库内明文行补齐调用方快照缺失的内容。
 * 界面快照可能早于 OCR 回写或来自精简列表，直接以它加密会永久丢掉这部分数据。
 */
func reconcilePlainSource(working *domain.ClipItem, prev domain.ClipItem) {
	if working.Title == "" && working.ContentText == "" && working.RichHTML == "" {
		working.Title, working.ContentText, working.RichHTML = prev.Title, prev.ContentText, prev.RichHTML
	}
	if working.OCRText == "" {
		working.OCRText = prev.OCRText
	}
	if strings.TrimSpace(working.MediaOriginalPath) == "" {
		working.MediaOriginalPath = prev.MediaOriginalPath
	}
	if strings.TrimSpace(working.MediaThumbPath) == "" {
		working.MediaThumbPath = prev.MediaThumbPath
	}
	if strings.TrimSpace(working.ContentHash) == "" {
		working.ContentHash = prev.ContentHash
	}
}

/**
 * reconcileEncryptedSource 处理密文行再次加密：调用方传入未解密的原始行时取用已解密的原内容，
 * 避免把空白正文写回覆盖密文；正文被编辑过时重新计算明文哈希。
 */
func reconcileEncryptedSource(working *domain.ClipItem, prev domain.ClipItem, body encryptedClipBody) {
	if working.Title == "" && working.ContentText == "" && working.RichHTML == "" && working.OCRText == "" {
		working.Title, working.ContentText = body.Title, body.ContentText
		working.RichHTML, working.OCRText = body.RichHTML, body.OCRText
	}
	if strings.TrimSpace(working.MediaOriginalPath) == "" {
		working.MediaOriginalPath = prev.MediaOriginalPath
	}
	if strings.TrimSpace(working.MediaThumbPath) == "" {
		working.MediaThumbPath = prev.MediaThumbPath
	}
	plainHash := body.ContentHash
	edited := working.ContentText != body.ContentText || working.RichHTML != body.RichHTML
	if working.ContentType != domain.ContentTypeImage && (edited || plainHash == "") {
		plainHash = textContentHash(*working)
	}
	if plainHash == "" {
		// 旧载荷的图片条目没有保存明文哈希，沿用原标识仍可保证非空且唯一，移出分组时会按图片内容重算。
		plainHash = prev.ContentHash
	}
	working.ContentHash = plainHash
}

/**
 * DecryptClipItem 在内存中解密单条加密记录并还原 Title/ContentText/RichHTML/OCRText，绝不回写数据库明文列。
 * 对应私密分组未解锁时返回 domain.ErrVaultLocked。
 */
func (s *VaultService) DecryptClipItem(_ context.Context, item domain.ClipItem) (domain.ClipItem, error) {
	if !item.IsEncrypted {
		return item, nil
	}
	if item.PinboardID == nil || *item.PinboardID <= 0 {
		return domain.ClipItem{}, domain.ErrVaultLocked
	}
	defer s.flushLockNotices()
	vaultID, dek, err := s.copySessionDEK(*item.PinboardID)
	if err != nil {
		return domain.ClipItem{}, err
	}
	defer ZeroBytes(dek)

	body, err := openBody(dek, vaultID, item)
	if err != nil {
		return domain.ClipItem{}, err
	}
	out := item
	out.Title = body.Title
	out.ContentText = body.ContentText
	out.RichHTML = body.RichHTML
	out.OCRText = body.OCRText
	return out, nil
}

/**
 * DecryptItemToPlain 把密文条目移出私密分组，恢复为 target 分组（nil 为无分组）中的普通条目。
 * 明文媒体、去重哈希与全文索引一并恢复；回收站状态、置顶与时间保持不变。
 * 提交失败时只删除没有其他条目引用的明文媒体，密文与原条目不受影响。
 * 敏感凭证离开口令保护后重新按 SecretExpiry 计时销毁。
 * @returns 分组未解锁返回 domain.ErrVaultLocked；条目不属于该分组返回 domain.ErrNotFound；
 *          target 本身是私密分组返回 domain.ErrEncryptedItemImmutable（应改用 EncryptClipItem 转入）。
 */
func (s *VaultService) DecryptItemToPlain(ctx context.Context, pinboardID, itemID int64, target *int64) error {
	if s.repo == nil {
		return fmt.Errorf("%w: nil vault repository", domain.ErrInvalidArgument)
	}
	defer s.flushLockNotices()
	s.opMu.Lock()
	defer s.opMu.Unlock()

	vaultID, dek, err := s.copySessionDEK(pinboardID)
	if err != nil {
		return err
	}
	defer ZeroBytes(dek)

	row, err := s.repo.GetClipItem(ctx, itemID)
	if err != nil {
		return err
	}
	if !row.IsEncrypted || row.PinboardID == nil || *row.PinboardID != pinboardID {
		return domain.ErrNotFound
	}

	var released []string
	files := newMediaReservation(ctx, s.repo)
	// 清理失败时登记仍在，下次启动会补做，不影响本次结果。
	defer func() { _ = files.finish(released) }()

	body, err := openBody(dek, vaultID, *row)
	if err != nil {
		return err
	}
	plain, err := s.openToPlainFiles(dek, vaultID, *row, body, files)
	if err != nil {
		return err
	}
	plain.PinboardID = target
	released, err = s.repo.RestorePlainClip(ctx, &plain)
	return err
}

/**
 * ReleaseVault 解除整个分组的加密：全部条目（含回收站）还原为该分组内的普通条目，再删除加密库与恢复密钥。
 * 分组本身保留并变为普通分组，回收站中的条目仍留在回收站。数据库改动在单个事务内完成，
 * 任一条解密、写文件或落库失败时整体回滚，加密库与全部密文保持原样。
 * 成功后该分组的内存密钥立即清零，并以 unlocked=false 触发状态回调。
 * @returns 还原的条目数。
 */
func (s *VaultService) ReleaseVault(ctx context.Context, pinboardID int64) (int, error) {
	if s.repo == nil {
		return 0, fmt.Errorf("%w: nil vault repository", domain.ErrInvalidArgument)
	}
	defer s.flushLockNotices()
	count, err := s.releaseVaultLocked(ctx, pinboardID)
	if err != nil {
		return 0, err
	}
	s.Lock(pinboardID)
	return count, nil
}

func (s *VaultService) releaseVaultLocked(ctx context.Context, pinboardID int64) (int, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	vaultID, dek, err := s.copySessionDEK(pinboardID)
	if err != nil {
		return 0, err
	}
	defer ZeroBytes(dek)

	rows, err := s.repo.ListAllEncryptedItems(ctx, pinboardID)
	if err != nil {
		return 0, err
	}
	var released []string
	files := newMediaReservation(ctx, s.repo)
	defer func() { _ = files.finish(released) }()

	// 先解开全部正文：任何一条损坏都在写出明文之前失败，同时得到文件名，一次登记完全部目标路径。
	bodies := make([]encryptedClipBody, len(rows))
	var targets []string
	for i, row := range rows {
		if bodies[i], err = openBody(dek, vaultID, row); err != nil {
			return 0, err
		}
		if !row.MediaEncrypted {
			continue
		}
		for _, media := range [][2]string{
			{row.MediaOriginalPath, bodies[i].MediaOriginalName},
			{row.MediaThumbPath, bodies[i].MediaThumbName},
		} {
			path, name := strings.TrimSpace(media[0]), sanitizedMediaName(media[1])
			if path != "" && name != "" {
				targets = append(targets, filepath.Join(filepath.Dir(path), name))
			}
		}
	}
	if err := files.add(targets...); err != nil {
		return 0, err
	}

	plains := make([]domain.ClipItem, 0, len(rows))
	for i, row := range rows {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		plain, err := s.openToPlainFiles(dek, vaultID, row, bodies[i], files)
		if err != nil {
			return 0, err
		}
		plains = append(plains, plain)
	}
	if released, err = s.repo.ReleaseVault(ctx, vaultID, plains); err != nil {
		return 0, err
	}
	return len(plains), nil
}

/**
 * openToPlainFiles 由已解密的正文生成普通条目，并把媒体还原为同目录下的明文文件。
 * 写出的文件都登记在 files 中，由调用方在提交或放弃后统一处理。
 */
func (s *VaultService) openToPlainFiles(
	dek []byte, vaultID int64, row domain.ClipItem, body encryptedClipBody, files *mediaReservation,
) (domain.ClipItem, error) {
	out := row
	out.Title, out.ContentText = body.Title, body.ContentText
	out.RichHTML, out.OCRText = body.RichHTML, body.OCRText
	out.IsEncrypted = false
	out.EncryptedPayload = nil
	out.MediaEncrypted = false
	if out.IsSecret && out.ExpiresAt == nil {
		// 移入时取消了倒计时，理由是口令保护；离开私密分组后必须重新计时，否则会成为永久明文。
		out.ExpiresAt = s.secretExpiry(s.clock().UTC())
	}

	var originalHash string
	restore := func(encPath, role, name string) (string, error) {
		encPath = strings.TrimSpace(encPath)
		if encPath == "" || !row.MediaEncrypted {
			return encPath, nil
		}
		plain, err := openMedia(dek, vaultID, row.ID, role, encPath)
		if err != nil {
			return "", err
		}
		defer ZeroBytes(plain)
		if role == mediaRoleOriginal {
			originalHash = domain.ComputeContentHash(domain.ContentTypeImage, "", "", plain, nil)
		}
		if name = sanitizedMediaName(name); name == "" {
			name = fallbackMediaName(plain)
		}
		return restoreMediaToFile(filepath.Dir(encPath), name, plain, files)
	}
	var err error
	if out.MediaOriginalPath, err = restore(row.MediaOriginalPath, mediaRoleOriginal, body.MediaOriginalName); err != nil {
		return domain.ClipItem{}, err
	}
	if out.MediaThumbPath, err = restore(row.MediaThumbPath, mediaRoleThumb, body.MediaThumbName); err != nil {
		return domain.ClipItem{}, err
	}

	// 旧载荷没有保存明文哈希，按采集时的同一算法重新计算，恢复后才能继续去重。
	out.ContentHash = body.ContentHash
	if out.ContentHash == "" || strings.HasPrefix(out.ContentHash, domain.EncryptedContentHashPrefix) {
		if out.ContentType == domain.ContentTypeImage && originalHash != "" {
			out.ContentHash = originalHash
		} else {
			out.ContentHash = textContentHash(out)
		}
	}
	return out, nil
}

/**
 * textContentHash 按剪贴板采集规则计算非图片条目的明文哈希。文件类条目的正文即逐行路径。
 */
func textContentHash(item domain.ClipItem) string {
	return domain.ComputeContentHash(item.ContentType, item.ContentText, item.RichHTML, nil, strings.Split(item.ContentText, "\n"))
}

/**
 * sealBody 序列化并加密条目载荷，AAD 绑定加密库与条目主键，防止密文在行间调换。
 */
func sealBody(dek []byte, vaultID, itemID int64, body encryptedClipBody) ([]byte, error) {
	key, err := DeriveSubkey(dek, hkdfInfoPayload)
	if err != nil {
		return nil, err
	}
	defer ZeroBytes(key)
	plain, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("vault: marshal clip body: %w", err)
	}
	defer ZeroBytes(plain)
	return EncryptAEAD(key, plain, vaultItemPayloadAAD(vaultID, itemID))
}

/**
 * openBody 解密条目载荷。
 */
func openBody(dek []byte, vaultID int64, item domain.ClipItem) (encryptedClipBody, error) {
	var body encryptedClipBody
	key, err := DeriveSubkey(dek, hkdfInfoPayload)
	if err != nil {
		return body, err
	}
	defer ZeroBytes(key)
	plain, err := DecryptAEAD(key, item.EncryptedPayload, vaultItemPayloadAAD(vaultID, item.ID))
	if err != nil {
		return body, fmt.Errorf("vault: decrypt clip %d: %w", item.ID, err)
	}
	defer ZeroBytes(plain)
	if err := json.Unmarshal(plain, &body); err != nil {
		return encryptedClipBody{}, fmt.Errorf("vault: decode decrypted clip %d: %w", item.ID, err)
	}
	return body, nil
}

/**
 * openMedia 在内存中解密 .enc 媒体文件。
 */
func openMedia(dek []byte, vaultID, itemID int64, role, encPath string) ([]byte, error) {
	key, err := DeriveSubkey(dek, hkdfInfoMedia)
	if err != nil {
		return nil, err
	}
	defer ZeroBytes(key)
	sealed, err := os.ReadFile(encPath)
	if err != nil {
		return nil, fmt.Errorf("vault: read encrypted media %s: %w", encPath, err)
	}
	plain, err := DecryptAEAD(key, sealed, vaultMediaAAD(vaultID, itemID, role))
	if err != nil {
		return nil, fmt.Errorf("vault: decrypt media %s: %w", encPath, err)
	}
	return plain, nil
}
