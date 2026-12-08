import { useCallback, useEffect, useState } from 'react';
import Login from './components/Login';
import ReviewList from './components/ReviewList';
import ReviewPage from './components/ReviewPage';

const reviewPath = /^\/r\/([^/]+)$/;

// navigate goes to a path of this single-page app without reloading.
export type Navigate = (path: string) => void;

export default function App() {
  const [path, setPath] = useState(window.location.pathname);

  useEffect(() => {
    const onPop = () => setPath(window.location.pathname + window.location.search);
    window.addEventListener('popstate', onPop);
    return () => window.removeEventListener('popstate', onPop);
  }, []);

  const navigate = useCallback<Navigate>((next) => {
    window.history.pushState(null, '', next);
    setPath(next);
  }, []);

  const review = reviewPath.exec(path);
  if (review) {
    return <ReviewPage key={review[1]} id={decodeURIComponent(review[1])} navigate={navigate} />;
  }
  if (path === '/login') {
    return <Login navigate={navigate} />;
  }
  return <ReviewList navigate={navigate} />;
}
