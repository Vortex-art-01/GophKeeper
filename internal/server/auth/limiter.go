package auth

import (
	"sync"
	"time"
)

const (
	// loginBurst — сколько попыток войти в одну учётную запись можно сделать
	// подряд.
	loginBurst = 10

	// loginInterval — за какое время восстанавливается одна попытка.
	loginInterval = 6 * time.Second

	// sweepSize — число логинов в памяти, при достижении которого забываются те,
	// у кого попытки уже восстановились.
	sweepSize = 10_000
)

// limiter ограничивает частоту входов в каждую учётную запись, чтобы пароль
// нельзя было подобрать через сервер. Устроен как ведро с жетонами: попытка
// забирает жетон, жетоны возвращаются с постоянной скоростью.
//
// Попытки считаются по логину, а не по адресу: адресов у атакующего может быть
// много. Обратная сторона — чужими попытками можно помешать пользователю войти на
// новом устройстве; уже открытых сессий это не касается.
type limiter struct {
	now func() time.Time

	mu sync.Mutex
	// full хранит для логина момент, когда его попытки восстановятся полностью.
	// Логина нет — доступны все попытки.
	full map[string]time.Time
}

func newLimiter(now func() time.Time) *limiter {
	return &limiter{now: now, full: make(map[string]time.Time)}
}

// allow сообщает, можно ли попробовать войти, и засчитывает попытку.
func (l *limiter) allow(login string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()

	full := l.full[login]
	if full.Before(now) {
		full = now
	}

	// Каждая попытка отодвигает полное восстановление на один интервал. Если до
	// него дальше, чем нужно на все попытки, значит, они исчерпаны.
	full = full.Add(loginInterval)
	if full.Sub(now) > loginBurst*loginInterval {
		return false
	}

	if len(l.full) >= sweepSize {
		l.sweep(now)
	}

	l.full[login] = full

	return true
}

// reset возвращает логину все попытки — после удачного входа.
func (l *limiter) reset(login string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	delete(l.full, login)
}

// sweep забывает логины, у которых попытки восстановились.
func (l *limiter) sweep(now time.Time) {
	for login, full := range l.full {
		if !full.After(now) {
			delete(l.full, login)
		}
	}
}
