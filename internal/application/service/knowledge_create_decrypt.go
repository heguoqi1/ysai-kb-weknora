package service

import (
	"context"
	"errors"
	"fmt"
	"mime/multipart"
	"path/filepath"
	"strconv"
	"strings"

	werrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/infrastructure/decrypt"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
)

// decryptableUploadExtensions are the extensions ysai-decryption can open.
// WeKnora does not accept .ett or .wpt, so they never reach this path.
// Every file with one of these extensions is sent for decryption; there is
// no check for whether the bytes are actually encrypted.
var decryptableUploadExtensions = map[string]struct{}{
	"xlsx": {}, "xlsm": {}, "xls": {}, "et": {},
	"docx": {}, "doc": {}, "wps": {}, "pdf": {},
}

// decryptUploadIfNeeded routes an upload through ysai-decryption when its
// extension is one the service can decrypt and the service is configured.
// It returns the plaintext file header and its file name on success, the
// original ones when decryption does not apply, and an *werrors.AppError
// when decryption was required and failed.
func decryptUploadIfNeeded(
	ctx context.Context, file *multipart.FileHeader, fileName string,
) (*multipart.FileHeader, string, error) {
	if _, ok := decryptableUploadExtensions[normalizeFileExtension(getFileType(fileName))]; !ok {
		return file, fileName, nil
	}

	cfg := decrypt.FromEnv()
	if !cfg.Configured() {
		logger.Warnf(ctx, "Decryption service is not configured; storing %s as uploaded", fileName)
		return file, fileName, nil
	}

	data, err := readMultipartFileContent(file)
	if err != nil {
		logger.Errorf(ctx, "Failed to read upload %s: %v", fileName, err)
		return nil, "", werrors.NewBadRequestError("读取上传文件失败")
	}

	meta := decrypt.Meta{}
	if userID, ok := types.UserIDFromContext(ctx); ok {
		meta.UserID = userID
	} else if tenantID, ok := ctx.Value(types.TenantIDContextKey).(uint64); ok {
		meta.UserID = strconv.FormatUint(tenantID, 10)
	}
	if requestID, ok := types.RequestIDFromContext(ctx); ok {
		meta.RequestID = requestID
	}

	result, err := decrypt.Decrypt(ctx, cfg, fileName, data, meta)
	if err != nil {
		return nil, "", decryptUploadError(ctx, err)
	}

	// The service names its output "{stem}-decrypted.{ext}". Keep the
	// uploaded base name and take only the extension, so the stored name
	// matches the plaintext it now holds.
	part := result.Parts[0]
	plainName := strings.TrimSuffix(fileName, filepath.Ext(fileName)) + filepath.Ext(part.Filename)
	plaintext, err := bytesToFileHeader(part.Content, plainName)
	if err != nil {
		logger.Errorf(ctx, "Failed to rebuild the file header for %s: %v", fileName, err)
		return nil, "", werrors.NewInternalServerError("解密结果处理失败")
	}

	logger.Infof(ctx, "Decrypted upload %s as %s (handler=%s job=%s)",
		fileName, plainName, result.HandlerID, result.JobID)
	return plaintext, plainName, nil
}

// decryptUploadError maps a client error to the HTTP-facing error. Only the
// code and message are logged; the plaintext never reaches the log.
func decryptUploadError(ctx context.Context, err error) error {
	var decryptErr *decrypt.Error
	if !errors.As(err, &decryptErr) {
		logger.Errorf(ctx, "Decryption failed: %v", err)
		return werrors.NewInternalServerError("解密失败")
	}

	logger.Errorf(ctx, "Decryption failed (kind=%d code=%s): %s",
		decryptErr.Kind, decryptErr.Code, decryptErr.Message)
	switch decryptErr.Kind {
	case decrypt.KindRejected:
		return werrors.NewBadRequestError(
			fmt.Sprintf("解密失败(%s): %s", decryptErr.Code, decryptErr.Message))
	case decrypt.KindUnavailable:
		return werrors.NewServiceUnavailableError("解密服务不可用，请稍后重试")
	case decrypt.KindAuth:
		return werrors.NewInternalServerError("解密服务鉴权或配置异常")
	case decrypt.KindBadResponse:
		return werrors.NewInternalServerError("解密服务返回异常")
	default:
		return werrors.NewInternalServerError("解密失败")
	}
}
