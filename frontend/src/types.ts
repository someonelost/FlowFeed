export interface User {
  id: number
  username: string
  display_name: string
  bio: string
  role: string
  created_at: number
}

export interface Video {
  id: number
  author_id: number
  title: string
  description: string
  media_path: string
  cover_path: string
  status: 'published' | 'deleted'
  published_at: number
  created_at: number
}

export interface Counts { likes: number; favorites: number; comments: number; views: number }
export interface Reaction { liked: boolean; favorited: boolean; following?: boolean }
export interface Card { video: Video; author: User; counts: Counts; reaction: Reaction }
export interface Page<T = Card> { items: T[]; next_cursor?: string; has_more: boolean }
export interface Comment { id: number; video_id: number; author_id: number; body: string; created_at: number }
export interface CommentPage extends Page<Comment> { authors: Record<number, User> }
export interface UserProfile {
  user: User
  published_count: number
  following_count: number
  follower_count: number
  is_following: boolean
}
export interface UserConnection { user: User; is_following: boolean }
export interface AccountSession { id: string; expires_at: number; current: boolean }
export interface Notification {
  id: number
  user_id: number
  actor_id: number
  video_id: number
  kind: string
  read: boolean
  created_at: number
  actor: Pick<User, 'id' | 'username' | 'display_name'>
}
export interface NotificationSummary { unread_count: number; through_id: number }
export interface NotificationPage extends NotificationSummary {
  items: Notification[]
  has_more: boolean
  next_before_id: number
}
export interface ReactionCommand {
  id: string
  active: boolean
  status: 'pending' | 'applied' | 'superseded' | 'rejected'
  version: number
}
export interface ReactionReceipt { accepted: boolean; command: ReactionCommand }
export interface DirectMessage {
  id: number
  sender_id: number
  recipient_id: number
  body: string
  created_at: number
  read: boolean
}
export interface Conversation { peer: User; last_message: DirectMessage; unread_count: number }
export interface ConversationPage extends Page<Conversation> { total_unread: number }
export interface MessagePage { items: DirectMessage[]; next_before_id: number; has_more: boolean }
