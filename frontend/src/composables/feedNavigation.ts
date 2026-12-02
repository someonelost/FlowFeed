// A trackpad gesture may contain many wheel events. One gesture moves one item.
export class FeedNavigation {
  private sum = 0
  private lastAt = 0
  private lockedUntil = 0

  consume(delta: number, now: number): -1 | 0 | 1 {
    if (!Number.isFinite(delta) || now < this.lockedUntil) return 0
    if (now - this.lastAt > 220 || Math.sign(delta) !== Math.sign(this.sum)) this.sum = 0
    this.lastAt = now; this.sum += delta
    if (Math.abs(this.sum) < 80) return 0
    const direction = this.sum > 0 ? 1 : -1
    this.sum = 0; this.lockedUntil = now + 650
    return direction
  }
}
