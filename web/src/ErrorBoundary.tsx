import { Component, type ReactNode } from "react";

/** Shows the error and a reload button instead of a blank page. */
export class ErrorBoundary extends Component<{ children: ReactNode }, { error?: Error }> {
  state: { error?: Error } = {};

  static getDerivedStateFromError(error: Error) {
    return { error };
  }

  render() {
    const { error } = this.state;
    if (!error) return this.props.children;
    return (
      <div className="page">
        <p className="error">画面の表示中にエラーが起きました: {error.message}</p>
        <button onClick={() => location.reload()}>再読み込み</button>
      </div>
    );
  }
}
