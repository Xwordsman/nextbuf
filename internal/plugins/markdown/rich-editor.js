import { Editor, Node } from '@tiptap/core';
import Image from '@tiptap/extension-image';
import { TaskItem, TaskList } from '@tiptap/extension-list';
import { TableKit } from '@tiptap/extension-table';
import { Markdown } from '@tiptap/markdown';
import { Selection, TextSelection } from '@tiptap/pm/state';
import StarterKit from '@tiptap/starter-kit';

const TaskItems = TaskItem.extend({
  parseHTML() {
    return [{
      tag: 'li[data-type="taskItem"]',
      priority: 51,
      getAttrs: (element) => ({ checked: element.dataset.checked === 'true' }),
    }];
  },
});

const visibilityLabels = { reply: '回复', like: '点赞', login: '登录' };

const VisibilityBlock = Node.create({
  name: 'visibilityBlock',
  group: 'block',
  content: 'block+',
  defining: true,
  addAttributes() {
    return { kind: { default: 'login', rendered: false } };
  },
  parseHTML() {
    return [{
      tag: 'div[data-visibility-block]',
      getAttrs: (element) => {
        const kind = element.dataset.visibilityBlock;
        return Object.hasOwn(visibilityLabels, kind) ? { kind } : false;
      },
    }];
  },
  renderHTML({ node }) {
    const { kind } = node.attrs;
    return ['div', { 'data-visibility-block': kind, 'data-visibility-label': `${visibilityLabels[kind]}后可见` }, 0];
  },
  renderMarkdown(node, helpers) {
    const { kind } = node.attrs;
    return `[${kind}]\n\n${helpers.renderChildren(node.content || [], '\n\n')}\n\n[/${kind}]`;
  },
});

function editableMarkup(html) {
  const template = document.createElement('template');
  template.innerHTML = html;
  for (const list of template.content.querySelectorAll('ul:has(> li > input[type="checkbox"])')) {
    const items = [...list.children];
    if (!items.every(item => item.querySelector(':scope > input[type="checkbox"]'))) continue;
    list.dataset.type = 'taskList';
    for (const item of items) {
      const checkbox = item.querySelector(':scope > input[type="checkbox"]');
      item.dataset.type = 'taskItem';
      item.dataset.checked = String(checkbox.checked);
      checkbox.remove();
    }
  }
  return template.innerHTML;
}

export function createRichEditor(element, source, html, description, onUpdate) {
  const textContent = () => ({
    type: 'doc',
    content: source.split('\n').map(line => ({
      type: 'paragraph',
      content: line ? [{ type: 'text', text: line }] : [],
    })),
  });
  const editor = new Editor({
    element,
    extensions: [
      StarterKit.configure({ link: { openOnClick: false, defaultProtocol: 'https' }, underline: false }),
      Image.configure({ inline: true }),
      TableKit,
      TaskList,
      TaskItems.configure({ nested: true }),
      VisibilityBlock,
      Markdown,
    ],
    content: html === null ? textContent() : editableMarkup(html),
    injectCSS: false,
    editorProps: {
      attributes: {
        class: 'markdown-body',
        role: 'textbox',
        'aria-label': '正文',
        'aria-multiline': 'true',
        'aria-describedby': description,
      },
    },
  });
  // Markdown rendering drops trailing spaces that are still needed when editing a mention.
  const trailingMention = html !== null && /(@(?:[a-z0-9_]|\\_){3,32})( +)$/.exec(source);
  if (trailingMention) {
    const [, mention, spaces] = trailingMention;
    const { doc, tr } = editor.state;
    const { $from: end } = Selection.atEnd(doc);
    if (end.parent.isTextblock && end.parent.textContent.endsWith(mention.replaceAll('\\_', '_'))) {
      tr.insertText(spaces, end.pos);
      tr.setSelection(TextSelection.create(tr.doc, end.pos + spaces.length));
      editor.view.dispatch(tr.setMeta('addToHistory', false));
    }
  }
  editor.on('update', onUpdate);
  return editor;
}

function allowedURL(value, protocols) {
  try {
    return protocols.includes(new URL(value, location.href).protocol);
  } catch {
    return false;
  }
}

function insertVisibility(editor, kind) {
  editor.chain().focus().command(({ tr }) => {
    const { doc, selection } = tr;
    const { from, to, empty } = selection;
    const { paragraph, visibilityBlock } = editor.schema.nodes;
    const placeholder = `此处输入${visibilityLabels[kind]}后可见的内容`;
    let content = empty ? paragraph.create(null, editor.schema.text(placeholder)) : doc.slice(from, to).content;
    if (!empty && content.firstChild?.isInline) content = paragraph.create(null, content);
    const block = visibilityBlock.create({ kind }, content);
    tr.replaceSelectionWith(block, false);
    if (empty && tr.docChanged) {
      tr.doc.nodesBetween(tr.mapping.map(from, -1), tr.mapping.map(to), (node, pos) => {
        if (node !== block) return;
        tr.setSelection(TextSelection.create(tr.doc, pos + 2, pos + 2 + placeholder.length));
        return false;
      });
    }
    return tr.docChanged;
  }).run();
}

export const richCommands = {
  reply: (editor) => insertVisibility(editor, 'reply'),
  like: (editor) => insertVisibility(editor, 'like'),
  login: (editor) => insertVisibility(editor, 'login'),
  bold: (editor) => editor.chain().focus().toggleBold().run(),
  italic: (editor) => editor.chain().focus().toggleItalic().run(),
  strike: (editor) => editor.chain().focus().toggleStrike().run(),
  inlineCode: (editor) => editor.chain().focus().toggleCode().run(),
  heading: (editor) => editor.chain().focus().toggleHeading({ level: 2 }).run(),
  list: (editor) => editor.chain().focus().toggleBulletList().run(),
  orderedList: (editor) => editor.chain().focus().toggleOrderedList().run(),
  quote: (editor) => editor.chain().focus().toggleBlockquote().run(),
  code: (editor) => editor.chain().focus().toggleCodeBlock().run(),
  table: (editor) => editor.chain().focus().insertTable({ rows: 2, cols: 2, withHeaderRow: true }).run(),
  rule: (editor) => editor.chain().focus().setHorizontalRule().run(),
  link: (editor) => {
    const href = window.prompt('链接地址', editor.getAttributes('link').href || 'https://')?.trim();
    if (href === undefined) return;
    const command = editor.chain().focus().extendMarkRange('link');
    if (href === '') command.unsetLink().run();
    else if (allowedURL(href, ['https:', 'http:', 'mailto:', 'tel:'])) {
      if (editor.state.selection.empty && !editor.isActive('link')) {
        command.insertContent({ type: 'text', text: href, marks: [{ type: 'link', attrs: { href } }] }).run();
      } else {
        command.setLink({ href }).run();
      }
    }
  },
  image: (editor) => {
    const src = window.prompt('图片地址', 'https://')?.trim();
    if (!src || !allowedURL(src, ['https:', 'http:'])) return;
    const alt = window.prompt('图片说明', '') ?? '';
    editor.chain().focus().setImage({ src, alt }).run();
  },
};
