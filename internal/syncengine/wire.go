package syncengine

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"image"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nishiki4love/AmberClipper/internal/domain"
	"github.com/nishiki4love/AmberClipper/internal/privacy"
	"github.com/nishiki4love/AmberClipper/internal/smartrule"
	"github.com/nishiki4love/AmberClipper/internal/storage"
)

const (
	/** maxRecordBytes 为单条记录序列化后的上限，超出的条目只留在本机。 */
	maxRecordBytes = 16 << 20
	/** maxTitleBytes 与 maxNameBytes 限制标题、应用名等短字段。 */
	maxTitleBytes = 64 << 10
	maxNameBytes  = 1 << 10
	/** maxImageBytes 与 maxImagePixels 限制图片文件大小与解码后的像素数，防止压缩炸弹。 */
	maxImageBytes  = 64 << 20
	maxImagePixels = 120_000_000
	/** maxClockEntries 限制一条记录的因果信息里可以出现的设备数。 */
	maxClockEntries = 128

	stateCausalPrefix  = "cv/"
	statePendingPrefix = "pend/"
	/** stateMergePrefix 登记尚不能执行的合并墓碑，键为「保留方标识/被合并标识」，值为墓碑本身，不含内容。 */
	stateMergePrefix = "merge/"
	/** stateExpiredPrefix 记录因保留策略没有写入的最新版本。写入流中的每个版本只读到一次，其他设备随后可能转来更旧的版本。 */
	stateExpiredPrefix = "old/"
	stateDeviceID      = "device_id"
)

/** maxStampNano 为格式上可接受的最晚时间，即 2200 年 1 月 1 日。超出后本机加一会溢出，也说明对端数据异常。 */
const maxStampNano int64 = 7_258_118_400 * int64(time.Second)

/**
 * maxClockLead 为远端时间允许领先本机的幅度。混合逻辑时钟会跟随见过的最大值，一台时钟错误的设备若不受限制，
 * 会让它的版本在所有并发修改中长期胜出。一天足以容纳时区设置错误。
 */
const maxClockLead = 24 * time.Hour

var wireUUID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

var mediaSumPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

/**
 * stamp 为一条记录某个版本的混合逻辑时钟。At 取「当前时间」与「旧值加一」的较大者，
 * 因此有先后关系的两次修改一定有序，时钟偏差只影响并发修改之间的取舍。
 * 全部设备按 At、N、Origin 的字典序取最大值，合并结果与到达顺序、重复次数无关。
 */
type stamp struct {
	At     int64  `json:"a"`
	N      int64  `json:"n"`
	Origin string `json:"o"`
}

func (s stamp) cmp(o stamp) int {
	return cmp.Or(cmp.Compare(s.At, o.At), cmp.Compare(s.N, o.N), cmp.Compare(s.Origin, o.Origin))
}

/**
 * mergeOrigin 为合并中派生的版本统一使用的署名，一经发布不可更改。派生版本的时间取自输入，可能来自时钟偏快的设备；
 * 若沿用某台真实设备的标识，版本向量会认为它包含了那台设备此后的全部修改，正常编辑就会被悄悄覆盖。
 * 派生版本只重新组合已有内容，原有修改仍以各自设备的标识留在因果历史里。
 */
const mergeOrigin = "00000000-0000-4000-8000-6d6572676564"

/**
 * next 返回紧跟在 s 与 o 之后的确定性版本。多台设备各自合并同一组输入时必须得到相同的版本，因此不使用当前时间与本机标识。
 */
func (s stamp) next(o stamp) stamp {
	return stamp{At: max(s.At, o.At) + 1, N: max(s.N, o.N) + 1, Origin: mergeOrigin}
}

func (s stamp) valid() bool {
	return s.At > 0 && s.At < maxStampNano && s.N > 0 && s.N < 1<<53 && wireUUID.MatchString(s.Origin)
}

func stampOf(m domain.SyncMeta) stamp {
	return stamp{At: m.UpdatedAt.UnixNano(), N: m.Version, Origin: m.OriginDevice}
}

/**
 * clock 为版本向量，记录内容包含了每台设备到何时为止的修改。
 * 它只用来判断两次修改是否互不知情，从而决定要不要保留落败的一方，不参与胜负判定。
 */
type clock map[string]int64

func (c clock) covers(o clock) bool {
	for dev, at := range o {
		if c[dev] < at {
			return false
		}
	}
	return true
}

func (c clock) join(others ...clock) clock {
	out := maps.Clone(c)
	if out == nil {
		out = clock{}
	}
	for _, o := range others {
		for dev, at := range o {
			out[dev] = max(out[dev], at)
		}
	}
	return out
}

func (s stamp) dot() clock {
	if s.At <= 0 || s.Origin == "" {
		return clock{}
	}
	return clock{s.Origin: s.At}
}

/**
 * recordMeta 为各类线上记录共有的标识与版本。History 是内容的因果历史。
 */
type recordMeta struct {
	UUID    string `json:"u"`
	Stamp   stamp  `json:"s"`
	History clock  `json:"h,omitempty"`
}

func (m recordMeta) history() clock { return m.History.join(m.Stamp.dot()) }

func (m recordMeta) valid() bool {
	if !wireUUID.MatchString(m.UUID) || !m.Stamp.valid() || len(m.History) > maxClockEntries {
		return false
	}
	for dev, at := range m.History {
		if !wireUUID.MatchString(dev) || at < 0 || at >= maxStampNano {
			return false
		}
	}
	return true
}

/**
 * latest 返回元数据中出现的最晚时间，因果历史中的时间同样会影响之后的判断。
 */
func (m recordMeta) latest() int64 {
	at := m.Stamp.At
	for _, v := range m.History {
		at = max(at, v)
	}
	return at
}

func (m recordMeta) sync() domain.SyncMeta {
	return domain.SyncMeta{UUID: m.UUID, Version: m.Stamp.N, UpdatedAt: time.Unix(0, m.Stamp.At).UTC(), OriginDevice: m.Stamp.Origin}
}

/**
 * wireClip 为条目的线上形式。不含本地主键、文件路径与内容摘要：路径只在本机有意义，摘要由接收方按内容重新计算。
 */
type wireClip struct {
	recordMeta
	Type          domain.ContentType `json:"t"`
	Title         string             `json:"ti,omitempty"`
	Text          string             `json:"tx,omitempty"`
	HTML          string             `json:"ht,omitempty"`
	OCR           string             `json:"oc,omitempty"`
	SourceApp     string             `json:"sa,omitempty"`
	SourceBundle  string             `json:"sb,omitempty"`
	SourceType    domain.SourceType  `json:"st,omitempty"`
	ContextApp    string             `json:"ca,omitempty"`
	ContextBundle string             `json:"cb,omitempty"`
	Width         int                `json:"w,omitempty"`
	Height        int                `json:"hg,omitempty"`
	Bytes         int64              `json:"b,omitempty"`
	Chars         int                `json:"c,omitempty"`
	Pinned        bool               `json:"p,omitempty"`
	Board         string             `json:"bd,omitempty"`
	Created       int64              `json:"cr"`
	Copied        int64              `json:"cp"`
	/** Media 为图片原始字节的 SHA-256，接收方据此定位并校验图片。 */
	Media string `json:"m,omitempty"`
}

/**
 * differs 判断两份内容是否有用户能感知的差别。置顶、归组与来源信息不值得保留副本，
 * 识别文字由机器生成，同样不计入。
 */
func (w wireClip) differs(o wireClip) bool {
	return w.Type != o.Type || w.Title != o.Title || w.Text != o.Text || w.HTML != o.HTML || w.Media != o.Media
}

/**
 * digest 在版本完全相同时分出确定的胜负。正常情况下同版本内容必然相同，从备份恢复资料库后可能例外。
 */
func (w wireClip) digest() string {
	raw, _ := json.Marshal([]any{w.Type, w.Title, w.Text, w.HTML, w.OCR, w.Media, w.Pinned})
	return sumHex(raw)
}

func (w wireClip) contentHash(media []byte) string {
	return domain.ComputeContentHash(w.Type, w.Text, w.HTML, media, nil)
}

type wireBoard struct {
	recordMeta
	Name        string `json:"nm"`
	Color       string `json:"co,omitempty"`
	Order       int    `json:"so,omitempty"`
	System      bool   `json:"sy,omitempty"`
	Rule        string `json:"ru,omitempty"`
	RuleVersion int    `json:"rv,omitempty"`
	Auto        bool   `json:"au,omitempty"`
	Created     int64  `json:"cr,omitempty"`
}

func (w wireBoard) digest() string {
	raw, _ := json.Marshal([]any{w.Name, w.Color, w.Order, w.Rule, w.RuleVersion, w.Auto})
	return sumHex(raw)
}

/**
 * wireTomb 为墓碑。Keep 非空表示它由合并相同内容产生，值为保留下来的标识，接收方只有在持有保留方时才能执行。
 */
type wireTomb struct {
	recordMeta
	Entity domain.SyncEntity `json:"e"`
	Keep   string            `json:"k,omitempty"`
}

func (w wireTomb) tombstone() domain.SyncTombstone {
	return domain.SyncTombstone{
		Entity: w.Entity, UUID: w.UUID, Version: w.Stamp.N, DeletedAt: time.Unix(0, w.Stamp.At).UTC(), OriginDevice: w.Stamp.Origin,
	}
}

/**
 * wireTouch 只更新最近复制时间。它只用于局域网：那里先对过清单，确定接收方持有正文。
 * WebDAV 的写入方无法得知接收方是否已按保留策略清掉该条目，因此重新复制时发送完整内容。
 */
type wireTouch struct {
	UUID   string `json:"u"`
	Copied int64  `json:"cp"`
}

/**
 * body 为一批改动。条目保留原始 JSON 逐条解析，单条格式错误不会连累整批。
 */
type body struct {
	Boards  []wireBoard       `json:"bs,omitempty"`
	Clips   []json.RawMessage `json:"cs,omitempty"`
	Touches []wireTouch       `json:"ts,omitempty"`
	Tombs   []wireTomb        `json:"ds,omitempty"`
}

func (b body) empty() bool {
	return len(b.Boards)+len(b.Clips)+len(b.Touches)+len(b.Tombs) == 0
}

/**
 * marshal 关闭 HTML 转义，富文本中的尖括号不会膨胀为六个字节。
 */
func marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

var htmlTag = regexp.MustCompile(`<[^>]*>`)

/**
 * sensitive 判断任一文本是否含有敏感凭证。富文本还要在去掉标签后再查：凭证可能被样式标签切成几段，
 * 以空串拼接能找回被切开的凭证，以空格拼接能保住相邻单元格之间的边界。
 */
func sensitive(texts ...string) bool {
	hit := func(s string) bool { _, ok := privacy.DetectSecret(s); return ok }
	for _, s := range texts {
		if s == "" {
			continue
		}
		if hit(s) {
			return true
		}
		if strings.ContainsAny(s, "<&") {
			if hit(html.UnescapeString(htmlTag.ReplaceAllString(s, ""))) || hit(html.UnescapeString(htmlTag.ReplaceAllString(s, " "))) {
				return true
			}
		}
	}
	return false
}

func (w wireClip) sensitive() bool { return sensitive(w.Title, w.Text, w.HTML, w.OCR) }

func syncableType(t domain.ContentType) bool {
	switch t {
	case domain.ContentTypeText, domain.ContentTypeRichText, domain.ContentTypeCode, domain.ContentTypeLink,
		domain.ContentTypeImage, domain.ContentTypeColor, domain.ContentTypeTemplate:
		return true
	default:
		// 文件与文件夹条目只有本机路径，密钥类型永不离开本机。
		return false
	}
}

/**
 * validate 校验来自远端的条目。组内设备同样可能被攻破或版本不同，任何越界字段都拒绝整条记录。
 */
func (w wireClip) validate() error {
	short := []string{w.SourceApp, w.SourceBundle, w.ContextApp, w.ContextBundle}
	for _, s := range short {
		if len(s) > maxNameBytes {
			return fmt.Errorf("%w: oversized field", ErrTampered)
		}
	}
	switch {
	case !w.valid(), !syncableType(w.Type), len(w.Title) > maxTitleBytes:
		return fmt.Errorf("%w: malformed clip", ErrTampered)
	case w.SourceType != "" && !w.SourceType.Valid():
		return fmt.Errorf("%w: unknown source type", ErrTampered)
	case w.Board != "" && !wireUUID.MatchString(w.Board):
		return fmt.Errorf("%w: malformed board reference", ErrTampered)
	case w.Copied <= 0 || w.Copied >= maxStampNano || w.Created <= 0 || w.Created >= maxStampNano:
		return fmt.Errorf("%w: clip time out of range", ErrTampered)
	case w.Width < 0 || w.Height < 0 || w.Bytes < 0 || w.Chars < 0:
		return fmt.Errorf("%w: negative size", ErrTampered)
	case (w.Type == domain.ContentTypeImage) != (w.Media != ""), w.Media != "" && !mediaSumPattern.MatchString(w.Media):
		return fmt.Errorf("%w: malformed media reference", ErrTampered)
	case w.Type != domain.ContentTypeImage && w.Text == "":
		return fmt.Errorf("%w: empty clip", ErrTampered)
	}
	return nil
}

func (w wireBoard) validate() error {
	name := strings.TrimSpace(w.Name)
	if !w.valid() || name == "" || len(w.Name) > maxNameBytes || len(w.Color) > maxNameBytes || len(w.Rule) > maxTitleBytes ||
		w.Created < 0 || w.Created >= maxStampNano {
		return fmt.Errorf("%w: malformed pinboard", ErrTampered)
	}
	if strings.TrimSpace(w.Rule) != "" {
		if _, err := smartrule.ParseAndValidate(w.Rule); err != nil {
			return fmt.Errorf("%w: invalid smart rule", ErrTampered)
		}
	}
	return nil
}

func (w wireTomb) validate() error {
	if !w.valid() || !w.Entity.Valid() ||
		w.Keep != "" && (w.Entity != domain.SyncEntityClip || w.Keep == w.UUID || !wireUUID.MatchString(w.Keep)) {
		return fmt.Errorf("%w: malformed tombstone", ErrTampered)
	}
	return nil
}

/**
 * checkImage 在完整解码之前先读取尺寸，拒绝像素数超限的图片。
 */
func checkImage(data []byte) error {
	if len(data) == 0 || len(data) > maxImageBytes {
		return fmt.Errorf("%w: image size", ErrTooLarge)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return fmt.Errorf("%w: undecodable image", ErrTampered)
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
		return fmt.Errorf("%w: image dimensions", ErrTooLarge)
	}
	return nil
}

/**
 * mediaSum 返回图片原始字节的 SHA-256。媒体目录以它命名原图，命名不符时才读取文件计算。
 */
func mediaSum(path string) (string, error) {
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if mediaSumPattern.MatchString(name) {
		return name, nil
	}
	data, err := readImageFile(path)
	if err != nil {
		return "", err
	}
	return sumHex(data), nil
}

func readImageFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() == 0 || info.Size() > maxImageBytes {
		return nil, ErrTooLarge
	}
	return os.ReadFile(path)
}

/**
 * causal 为一条记录在本机保存的因果信息。History 属于当前内容，Seen 还包含已经处理过的落败版本，
 * 用来避免同一份冲突被反复登记。
 */
type causal struct {
	History clock `json:"h"`
	Seen    clock `json:"s,omitempty"`
}

func decodeCausal(raw string) causal {
	var c causal
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &c)
	}
	return c
}

/**
 * skipReason 说明条目为何没有发送，供界面汇总提示。
 */
type skipReason int

const (
	sendOK skipReason = iota
	skipPrivate
	skipType
	skipSensitive
	skipImages
	skipTooLarge
	skipMissingFile
)

/**
 * exporter 把本机记录转换为线上形式，并执行全部出站排除规则。两种传输都只能经由它取得内容。
 */
type exporter struct {
	repo          *storage.SyncRepository
	includeImages bool
	causal        map[string]string
	pending       map[string]pendingBoard
}

type pendingBoard struct {
	board string
	stamp stamp
}

func newExporter(ctx context.Context, repo *storage.SyncRepository, includeImages bool) (*exporter, error) {
	x := &exporter{repo: repo, includeImages: includeImages, pending: map[string]pendingBoard{}}
	var err error
	if x.causal, err = repo.StatesWithPrefix(ctx, stateCausalPrefix); err != nil {
		return nil, err
	}
	pending, err := repo.StatesWithPrefix(ctx, statePendingPrefix)
	if err != nil {
		return nil, err
	}
	for key, value := range pending {
		board, clip, ok := strings.Cut(strings.TrimPrefix(key, statePendingPrefix), "/")
		var s stamp
		if ok && json.Unmarshal([]byte(value), &s) == nil {
			x.pending[clip] = pendingBoard{board: board, stamp: s}
		}
	}
	return x, nil
}

func (x *exporter) meta(m domain.SyncMeta) recordMeta {
	s := stampOf(m)
	return recordMeta{UUID: m.UUID, Stamp: s, History: decodeCausal(x.causal[stateCausalPrefix+m.UUID]).History.join(s.dot())}
}

/**
 * convertClip 只做字段映射，不判断能否发送。合并时也用它把本机条目放到同一形式下比较。
 */
func convertClip(c domain.SyncClip) wireClip {
	it := c.Item
	s := stampOf(c.Meta)
	w := wireClip{
		recordMeta: recordMeta{UUID: c.Meta.UUID, Stamp: s, History: s.dot()},
		Type:       it.ContentType, Title: it.Title, Text: it.ContentText, HTML: it.RichHTML, OCR: it.OCRText,
		SourceApp: it.SourceApp, SourceBundle: it.SourceBundleID, SourceType: it.SourceType,
		ContextApp: it.ContextApp, ContextBundle: it.ContextBundleID,
		Width: it.ImageWidth, Height: it.ImageHeight, Bytes: it.ByteSize, Chars: it.CharCount,
		Pinned: it.IsPinned, Board: c.PinboardUUID, Created: it.CreatedAt.UnixNano(), Copied: it.LastCopiedAt.UnixNano(),
	}
	// 线上形式经过 JSON，非法字节会被替换；本机一侧做同样处理，比较结果才与对端一致。
	for _, p := range []*string{&w.Title, &w.Text, &w.HTML, &w.OCR, &w.SourceApp, &w.SourceBundle, &w.ContextApp, &w.ContextBundle} {
		if !utf8.ValidString(*p) {
			*p = strings.ToValidUTF8(*p, "\uFFFD")
		}
	}
	if it.ContentType == domain.ContentTypeImage && it.MediaOriginalPath != "" {
		w.Media, _ = mediaSum(it.MediaOriginalPath)
	}
	return w
}

/**
 * clip 转换一条本机条目。存储层已经排除敏感凭证、密文行与回收站，这里再查一次状态位，
 * 并用当前的识别规则重新扫描内容：条目可能在规则完善之前采集，或者由用户编辑后才含有凭证。
 */
func (x *exporter) clip(c domain.SyncClip) (wireClip, []byte, skipReason) {
	it := c.Item
	switch {
	case it.IsSecret, it.IsEncrypted, it.MediaEncrypted, len(it.EncryptedPayload) > 0, it.DeletedAt != nil,
		strings.HasPrefix(it.ContentHash, domain.EncryptedContentHashPrefix):
		return wireClip{}, nil, skipPrivate
	case !syncableType(it.ContentType):
		return wireClip{}, nil, skipType
	case it.ContentType == domain.ContentTypeImage && !x.includeImages:
		return wireClip{}, nil, skipImages
	}
	w := convertClip(c)
	w.recordMeta = x.meta(c.Meta)
	if p, ok := x.pending[w.UUID]; ok && w.Board == "" && p.stamp == w.Stamp {
		// 所属分组尚未到达本机，保留对端给出的归属，否则本机快照会把它抹掉。
		w.Board = p.board
	}
	if w.Type == domain.ContentTypeImage && w.Media == "" {
		return wireClip{}, nil, skipMissingFile
	}
	if w.sensitive() {
		return wireClip{}, nil, skipSensitive
	}
	if err := w.validate(); err != nil {
		return wireClip{}, nil, skipTooLarge
	}
	raw, err := marshal(w)
	if err != nil || len(raw) > maxRecordBytes {
		return wireClip{}, nil, skipTooLarge
	}
	return w, raw, sendOK
}

func (x *exporter) board(b domain.SyncPinboard) (wireBoard, skipReason) {
	// 版本为零的系统分组从未被修改过，各设备自行预置，不需要传输。
	if b.Board.IsEncrypted || b.Board.VaultID != nil || b.Meta.Version <= 0 {
		return wireBoard{}, skipPrivate
	}
	w := wireBoard{
		recordMeta: x.meta(b.Meta), Name: b.Board.Name, Color: b.Board.ColorToken, Order: b.Board.SortOrder,
		System: b.Board.IsSystem, Rule: b.Board.SmartRuleJSON, RuleVersion: b.Board.SmartRuleVersion,
		Auto: b.Board.AutoApplyEnabled, Created: max(0, b.Board.CreatedAt.UnixNano()),
	}
	if sensitive(w.Name, w.Rule) {
		return wireBoard{}, skipSensitive
	}
	if w.validate() != nil {
		return wireBoard{}, skipTooLarge
	}
	return w, sendOK
}

func (x *exporter) tomb(t storage.Tombstone) wireTomb {
	w := wireTomb{
		recordMeta: x.meta(domain.SyncMeta{UUID: t.UUID, Version: t.Version, UpdatedAt: t.DeletedAt, OriginDevice: t.OriginDevice}),
		Entity:     t.Entity, Keep: t.MergedInto,
	}
	// 理由见 applier.state：删除同时针对已经处理过的落败版本。
	w.History = w.History.join(decodeCausal(x.causal[stateCausalPrefix+t.UUID]).Seen)
	return w
}

/**
 * stillSendable 在真正发送之前复核条目此刻仍可离开本机，且内容没有在收集之后变化。
 */
func (x *exporter) stillSendable(ctx context.Context, m recordMeta) (bool, error) {
	c, err := x.repo.Clip(ctx, m.UUID)
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return stampOf(c.Meta) == m.Stamp, nil
}
