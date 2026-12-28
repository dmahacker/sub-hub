import { memo } from 'react'
import Markdown, { type Components } from 'react-markdown'
import remarkGfm from 'remark-gfm'

const components: Components = {
  // Model output must not initiate requests just by opening a saved run.
  img: ({ alt }) => alt,
  a: ({ href, children }) => href && /^https?:\/\//i.test(href)
    ? <a href={href} target="_blank" rel="noopener noreferrer">{children}</a>
    : children,
  table: ({ children }) => <div className="ai-answer-table"><table>{children}</table></div>,
}

// Don't reparse completed answers while polling an active run.
export const AIAnswer = memo(function AIAnswer({ text }: { text: string }) {
  return (
    <div className="ai-answer" role="region" aria-label="AI 回复" tabIndex={0}>
      <Markdown remarkPlugins={[remarkGfm]} components={components}>{text}</Markdown>
    </div>
  )
})
