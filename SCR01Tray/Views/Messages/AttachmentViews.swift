import SwiftUI
import UniformTypeIdentifiers

#if os(macOS)
import AppKit
#else
import UIKit
#endif

extension Image {
    /// A picture from encoded bytes (JPEG, PNG, GIF, HEIC); nil when they are none.
    init?(encoded data: Data) {
        #if os(macOS)
        guard let image = NSImage(data: data) else { return nil }
        self.init(nsImage: image)
        #else
        guard let image = UIImage(data: data) else { return nil }
        self.init(uiImage: image)
        #endif
    }
}

/// Bytes to save with Save Attachment (.fileExporter).
struct AttachmentFile: FileDocument {
    static var readableContentTypes: [UTType] { [.data] }
    static var writableContentTypes: [UTType] { [.data] }

    let data: Data
    let contentType: UTType

    init(data: Data, mimeType: String) {
        self.data = data
        contentType = UTType(mimeType: mimeType) ?? .data
    }

    init(configuration: ReadConfiguration) throws {
        data = configuration.file.regularFileContents ?? Data()
        contentType = .data
    }

    func fileWrapper(configuration: WriteConfiguration) throws -> FileWrapper {
        FileWrapper(regularFileWithContents: data)
    }
}

extension Scr01_V1_MmsPart {
    /// The name to save the part as.
    var fileName: String {
        let cleaned = name.components(separatedBy: CharacterSet(charactersIn: "/\\:").union(.controlCharacters)).joined()
        if !cleaned.isEmpty { return cleaned }
        let ext = UTType(mimeType: contentType)?.preferredFilenameExtension ?? "bin"
        return isImage ? "Photo.\(ext)" : "Attachment.\(ext)"
    }
}

// MARK: - In a bubble

/// An MMS picture in a bubble: its thumbnail, fetched when the list did not carry it.
/// Tapping opens the full picture.
struct MmsImageThumbnail: View {
    @Environment(MessagesStore.self) private var store
    let message: SMSMessage
    let part: Scr01_V1_MmsPart

    @State private var data: Data?
    @State private var failed = false
    @State private var showsViewer = false

    private var aspect: CGFloat {
        part.width > 0 && part.height > 0 ? CGFloat(part.width) / CGFloat(part.height) : 4 / 3
    }

    var body: some View {
        Button { showsViewer = true } label: {
            Group {
                if let data, let image = Image(encoded: data) {
                    image
                        .resizable()
                        .aspectRatio(contentMode: .fit)
                } else {
                    Rectangle()
                        .fill(.fill.tertiary)
                        .aspectRatio(aspect, contentMode: .fit)
                        .overlay {
                            if failed {
                                Image(systemName: "photo")
                                    .foregroundStyle(.secondary)
                            } else {
                                ProgressView().controlSize(.small)
                            }
                        }
                }
            }
            .frame(maxWidth: 240, maxHeight: 320)
            .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))
        }
        .buttonStyle(.plain)
        .accessibilityLabel(Text("Photo"))
        .accessibilityHint(Text("Opens the photo"))
        .task(id: "\(message.key):\(part.id)") {
            guard data == nil else { return }
            do {
                data = try await store.partData(message, part, thumbnail: true)
                failed = data?.isEmpty != false
            } catch {
                failed = true
            }
        }
        .sheet(isPresented: $showsViewer) {
            AttachmentViewer(message: message, part: part)
                .environment(store)
        }
    }
}

/// A part that is not a picture (a contact card): its name and Save.
struct AttachmentFileRow: View {
    let message: SMSMessage
    let part: Scr01_V1_MmsPart

    var body: some View {
        HStack(spacing: 8) {
            Image(systemName: part.contentType.lowercased().contains("vcard") ? "person.crop.square" : "doc")
                .font(.title3)
            VStack(alignment: .leading, spacing: 0) {
                Text(part.fileName)
                    .lineLimit(1)
                if part.size > 0 {
                    Text(ByteCountFormatter.string(fromByteCount: part.size, countStyle: .file))
                        .font(.caption)
                        .opacity(0.8)
                }
            }
            SaveAttachmentButton(message: message, part: part, iconOnly: true)
        }
    }
}

/// Fetches a part and offers it to save.
struct SaveAttachmentButton: View {
    @Environment(MessagesStore.self) private var store
    let message: SMSMessage
    let part: Scr01_V1_MmsPart
    var iconOnly = false

    @State private var file: AttachmentFile?
    @State private var isLoading = false
    @State private var error: String?

    var body: some View {
        Button {
            Task { await load() }
        } label: {
            if isLoading {
                ProgressView().controlSize(.small)
            } else if iconOnly {
                Label("Save Attachment…", systemImage: "square.and.arrow.down").labelStyle(.iconOnly)
            } else {
                Label("Save Attachment…", systemImage: "square.and.arrow.down")
            }
        }
        .buttonStyle(.borderless)
        .disabled(isLoading || message.id < 0)
        .help("Save Attachment…")
        .fileExporter(
            isPresented: Binding(get: { file != nil }, set: { if !$0 { file = nil } }),
            document: file,
            contentType: file?.contentType ?? .data,
            defaultFilename: part.fileName
        ) { result in
            if case .failure(let failure) = result { error = failure.localizedDescription }
            file = nil
        }
        .alert("Couldn't Save", isPresented: Binding(get: { error != nil }, set: { if !$0 { error = nil } })) {
            Button("OK", role: .cancel) {}
        } message: {
            Text(error ?? "")
        }
    }

    private func load() async {
        isLoading = true
        defer { isLoading = false }
        do {
            let data = try await store.partData(message, part, thumbnail: false)
            file = AttachmentFile(data: data, mimeType: part.contentType)
        } catch {
            self.error = ADBMonitor.message(error)
        }
    }
}

/// The full picture, with Share and Save.
struct AttachmentViewer: View {
    @Environment(MessagesStore.self) private var store
    @Environment(\.dismiss) private var dismiss
    let message: SMSMessage
    let part: Scr01_V1_MmsPart

    @State private var data: Data?
    @State private var error: String?
    @State private var file: AttachmentFile?

    var body: some View {
        NavigationStack {
            Group {
                if let data, let image = Image(encoded: data) {
                    ScrollView([.horizontal, .vertical]) {
                        image
                            .resizable()
                            .aspectRatio(contentMode: .fit)
                            .containerRelativeFrame([.horizontal, .vertical])
                    }
                    .accessibilityLabel(Text("Photo"))
                } else if let error {
                    ContentUnavailableView("Couldn't Load the Photo", systemImage: "photo", description: Text(error))
                } else {
                    ProgressView()
                }
            }
            .navigationTitle(part.fileName)
            #if os(iOS)
            .navigationBarTitleDisplayMode(.inline)
            #endif
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Done") { dismiss() }
                }
                if let data, let image = Image(encoded: data) {
                    ToolbarItem(placement: .primaryAction) {
                        ShareLink(item: image, preview: SharePreview(part.fileName, image: image))
                    }
                    ToolbarItem(placement: .primaryAction) {
                        Button("Save Attachment…", systemImage: "square.and.arrow.down") {
                            file = AttachmentFile(data: data, mimeType: part.contentType)
                        }
                        .disabled(message.id < 0)
                    }
                }
            }
            .fileExporter(
                isPresented: Binding(get: { file != nil }, set: { if !$0 { file = nil } }),
                document: file,
                contentType: file?.contentType ?? .data,
                defaultFilename: part.fileName
            ) { result in
                if case .failure(let failure) = result { error = failure.localizedDescription }
                file = nil
            }
        }
        #if os(macOS)
        .frame(minWidth: 480, idealWidth: 720, minHeight: 360, idealHeight: 560)
        #endif
        .task {
            do {
                data = try await store.partData(message, part, thumbnail: false)
            } catch {
                self.error = ADBMonitor.message(error)
            }
        }
    }
}

/// An MMS whose message is not here yet: waiting, downloading, failed or expired, with
/// Download where it can be tried.
struct MmsNoticeView: View {
    @Environment(MessagesStore.self) private var store
    let message: SMSMessage

    private var state: Scr01_V1_MmsDownload {
        message.mmsDownload == .unspecified ? .pending : message.mmsDownload
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Label {
                VStack(alignment: .leading, spacing: 2) {
                    Text(message.subject.isEmpty ? String(localized: "Multimedia Message") : message.subject)
                        .fontWeight(.medium)
                    Text(detail)
                        .font(.caption)
                        .opacity(0.8)
                }
            } icon: {
                if state == .downloading {
                    ProgressView().controlSize(.small)
                } else {
                    Image(systemName: state == .failed ? "exclamationmark.circle" : "photo.on.rectangle")
                }
            }
            if state == .pending || state == .failed {
                Button("Download", systemImage: "arrow.down.circle") {
                    Task { await store.download(message) }
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
                .disabled(!store.canMarkRead || message.id <= 0)
            }
        }
        .font(.callout)
    }

    private var detail: String {
        let size = message.mmsSize > 0 ? ByteCountFormatter.string(fromByteCount: message.mmsSize, countStyle: .file) : nil
        switch state {
        case .downloading:
            return String(localized: "Downloading…")
        case .failed:
            return String(localized: "Couldn't download")
        case .expired:
            return String(localized: "Expired")
        default:
            if let size { return String(localized: "\(size), not downloaded yet") }
            return String(localized: "Not downloaded yet")
        }
    }
}

// MARK: - Composer

/// The pictures added to a message, with a button to take each out.
struct DraftAttachmentStrip: View {
    let draft: MessageDraft

    var body: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 8) {
                ForEach(draft.attachments) { attachment in
                    ZStack(alignment: .topTrailing) {
                        Group {
                            if attachment.isImage, let image = Image(encoded: attachment.data) {
                                image
                                    .resizable()
                                    .aspectRatio(contentMode: .fill)
                            } else {
                                Image(systemName: "doc")
                                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                                    .background(.fill.tertiary)
                            }
                        }
                        .frame(width: 64, height: 64)
                        .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                        .accessibilityLabel(Text(attachment.name))

                        Button {
                            draft.remove(attachment)
                        } label: {
                            Label("Remove", systemImage: "xmark.circle.fill")
                                .labelStyle(.iconOnly)
                                .symbolRenderingMode(.palette)
                                .foregroundStyle(.white, .black.opacity(0.6))
                                .font(.title3)
                        }
                        .buttonStyle(.plain)
                        .padding(2)
                        .help("Remove")
                    }
                }
                if draft.isAdding {
                    ProgressView()
                        .controlSize(.small)
                        .frame(width: 64, height: 64)
                }
            }
            .padding(.vertical, 2)
        }
    }
}
