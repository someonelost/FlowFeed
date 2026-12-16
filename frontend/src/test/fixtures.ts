import type { Card, User } from '../types'

export function makeUser(id: number): User {
  return { id, username: 'user_' + id, display_name: '用户 ' + id, bio: '', role: 'user', created_at: 1 }
}
export function makeCard(id = 1, authorID = 8): Card {
  return {
    video: { id, author_id: authorID, title: '作品 ' + id, description: '', media_path: '/media/' + authorID + '/video.webm', cover_path: '', status: 'published', published_at: 1, created_at: 1 },
    author: makeUser(authorID), counts: { likes: 0, comments: 0, favorites: 0, views: 0 }, reaction: { liked: false, favorited: false, following: false },
  }
}
