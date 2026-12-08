package device

import (
	"errors"
)

// ClearIfMatches 只在当前凭据仍然等于 expected 时清除。
//
// 比较与删除在同一把凭据库锁（进程内互斥 + 跨进程文件锁）下完成，因此不会
// 出现「读到旧凭据 → CLI 写入新凭据 → 把新凭据删掉」的窗口。设备被吊销时
// 必须用它，而不是先 Load 再 Clear。
//
// 返回 cleared 说明本次是否真的删除了条目；当前凭据已经不匹配时返回
// (false, nil)，调用方应把「新凭据」当作权威事实。
func (s *CredentialStore) ClearIfMatches(expected Credentials) (bool, error) {
	credentialStoreMu.Lock()
	defer credentialStoreMu.Unlock()
	lock, err := s.acquireLock()
	if err != nil {
		return false, err
	}
	defer lock.Unlock()

	current, err := s.loadLocked()
	switch {
	case errors.Is(err, ErrNoCredentials):
		// 已经被别人清掉了：目标状态已达成。
		return true, nil
	case err != nil:
		return false, err
	}
	if current.DeviceID != expected.DeviceID || current.RefreshToken != expected.RefreshToken {
		return false, nil
	}
	if err := s.removeLegacyLocked(); err != nil {
		return false, err
	}
	if err := s.backend().Delete(s.service(), s.account()); err != nil && !errors.Is(err, ErrSecretNotFound) {
		return false, s.unavailableWithLegacy(err)
	}
	return true, nil
}