export interface MatchTextProps {
  text: string;
  /** What the reader typed. Each word is marked wherever it occurs; an empty query marks nothing. */
  query: string;
}

function escapeForPattern(word: string): string {
  return word.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

/**
 * A name with the parts the reader searched for marked in it, so a result says why it is one.
 * The mark is weight and ink only: a filled highlight in a list of results reads as a selection.
 */
export function MatchText({ text, query }: MatchTextProps) {
  // The longest first, so a word that contains another typed word is marked whole.
  const words = query.trim().split(/\s+/).filter(Boolean).sort((left, right) => right.length - left.length);
  if (words.length === 0) return <>{text}</>;
  const parts = text.split(new RegExp(`(${words.map(escapeForPattern).join('|')})`, 'gi'));
  if (parts.length === 1) return <>{text}</>;
  return (
    <>
      {parts.map((part, index) => (index % 2 === 1 ? <mark key={index} className="match-text">{part}</mark> : part))}
    </>
  );
}
