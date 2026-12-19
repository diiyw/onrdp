// Compiled inside the pinned RustDesk crate. One registration per login,
// never a global "current" session. Packet memory is borrowed for this call.
use crate::flutter::sessions;
use base::message_proto::{video_frame, SupportedDecoding, VideoFrame};
use uuid::Uuid;

type Sink = extern "C" fn(u64, usize, u32, *const u8, usize) -> u32;
const AVC: u32 = 1;
const HEVC: u32 = 2;

#[derive(Clone, Copy)]
pub(crate) struct Video {
    port: u64,
    codecs: u32,
    sink: Sink,
}

impl Video {
    pub fn advertise(self, supported: &mut SupportedDecoding) {
        supported.ability_h264 = i32::from(self.codecs & AVC != 0);
        supported.ability_h265 = i32::from(self.codecs & HEVC != 0);
    }

    // None means the ordinary RustDesk decoder handles this codec.
    pub fn forward(self, video: &VideoFrame) -> Option<bool> {
        let (codec, frames) = match video.union.as_ref()? {
            video_frame::Union::H264s(v) => (AVC, v),
            video_frame::Union::H265s(v) => (HEVC, v),
            _ => return None,
        };
        if self.codecs & codec == 0 {
            return Some(false);
        }
        for frame in &frames.frames {
            let bytes = &frame.data;
            if (self.sink)(
                self.port,
                video.display as usize,
                codec,
                bytes.as_ptr(),
                bytes.len(),
            ) == 0
            {
                return Some(false);
            }
        }
        Some(true)
    }
}

// Called between session_add and session_start. All data crossing this ABI is
// fixed-width or pointer-sized, with no Rust allocator ownership in the caller.
#[no_mangle]
pub unsafe extern "C" fn onrdp_rustdesk_video_v1(
    id: *const [u8; 16],
    port: u64,
    codecs: u32,
    sink: Sink,
) -> u32 {
    if id.is_null() || codecs == 0 || codecs & !(AVC | HEVC) != 0 {
        return 0;
    }
    let Some(session) = sessions::get_session_by_session_id(&Uuid::from_bytes(*id)) else {
        return 0;
    };
    session.lc.write().unwrap().onrdp_video = Some(Video { port, codecs, sink });
    1
}

// The viewer can reject a packet after it has left the relay. Renegotiate
// immediately even if no more frames arrive on an idle desktop.
#[no_mangle]
pub unsafe extern "C" fn onrdp_rustdesk_fallback_v1(id: *const [u8; 16], display: i32) {
    if id.is_null() {
        return;
    }
    if let Some(session) = sessions::get_session_by_session_id(&Uuid::from_bytes(*id)) {
        crate::client::onrdp_fallback(&session, display);
    }
}
