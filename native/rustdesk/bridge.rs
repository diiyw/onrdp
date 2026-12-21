// Minimal Flutter Rust Bridge 1.80 ABI used by internal/rustdesk/bridge.go.
// Compiled as src/bridge_generated.rs instead of the Flutter UI bindings.
// OnRDP calls these functions from its session workers, never the UI thread.
use crate::flutter_ffi::{self as api, EventToUI};
use flutter_rust_bridge::{
    rust2dart::{IntoIntoDart, Rust2Dart},
    DartAbi, IntoDart, StreamSink,
};
use uuid::Uuid;

impl IntoIntoDart<DartAbi> for EventToUI {
    fn into_into_dart(self) -> DartAbi {
        match self {
            Self::Event(s) => vec![0.into_dart(), s.into_dart()].into_dart(),
            Self::Rgba(i) => vec![1.into_dart(), i.into_dart()].into_dart(),
            Self::Texture(..) | Self::Cursor { .. } => ().into_dart(),
        }
    }
}

#[repr(C)]
pub struct Bytes {
    data: *mut u8,
    len: i32,
}
type Buf = *mut Bytes;

#[no_mangle]
pub extern "C" fn new_uint_8_list_0(len: i32) -> Buf {
    let data = Box::into_raw(vec![0u8; len as usize].into_boxed_slice()) as *mut u8;
    Box::into_raw(Box::new(Bytes { data, len }))
}

// The Go bridge transfers exactly one allocation from new_uint_8_list_0
// for every non-null byte argument. A null optional string is None.
unsafe fn take(buf: Buf) -> Box<[u8]> {
    let b = Box::from_raw(buf);
    Box::from_raw(std::ptr::slice_from_raw_parts_mut(b.data, b.len as usize))
}

unsafe fn text(buf: Buf) -> String {
    String::from_utf8_lossy(&take(buf)).into_owned()
}

unsafe fn id(buf: Buf) -> Uuid {
    Uuid::from_slice(&take(buf)).unwrap_or_default()
}

fn sync(value: impl IntoDart) -> *mut DartAbi {
    Box::into_raw(Box::new(
        vec![value.into_dart(), true.into_dart()].into_dart(),
    ))
}

#[no_mangle]
pub unsafe extern "C" fn free_WireSyncReturn(result: *mut DartAbi) {
    if !result.is_null() {
        drop(Box::from_raw(result));
    }
}

#[no_mangle]
pub unsafe extern "C" fn wire_session_add_sync(
    session: Buf,
    target: Buf,
    files: bool,
    camera: bool,
    forward: bool,
    rdp: bool,
    terminal: bool,
    switch: Buf,
    relay: bool,
    password: Buf,
    shared: bool,
    token: Buf,
    login: Buf,
) -> *mut DartAbi {
    let token = if token.is_null() {
        None
    } else {
        Some(text(token))
    };
    sync(
        api::session_add_sync(
            id(session),
            text(target),
            files,
            camera,
            forward,
            rdp,
            terminal,
            text(switch),
            relay,
            text(password),
            shared,
            token,
            text(login),
        )
        .0,
    )
}

#[no_mangle]
pub unsafe extern "C" fn wire_session_start(port: i64, session: Buf, target: Buf) {
    let reply = Rust2Dart::new(port);
    if let Err(err) = api::session_start(StreamSink::new(reply.clone()), id(session), text(target))
    {
        reply.error("session".into(), err.to_string());
    }
}

macro_rules! wire {
    ($name:ident ($($arg:ident : $ty:ty),*) => $expr:expr) => {
        #[no_mangle]
        pub unsafe extern "C" fn $name(port:i64,$($arg:$ty),*) {
            Rust2Dart::new(port).success($expr);
        }
    };
}
macro_rules! immediate {
    ($name:ident ($($arg:ident : $ty:ty),*) => $expr:expr) => {
        #[no_mangle]
        pub unsafe extern "C" fn $name($($arg:$ty),*) -> *mut DartAbi {
            sync($expr.0)
        }
    };
}

wire!(wire_main_get_version() => api::main_get_version());
wire!(wire_main_init(a:Buf,b:Buf) => api::main_init(text(a),text(b)));
wire!(wire_main_set_local_option(k:Buf,v:Buf) => api::main_set_local_option(text(k),text(v)));
wire!(wire_session_close(s:Buf) => api::session_close(id(s)));
immediate!(wire_session_get_rgba_size(s:Buf,d:usize) => api::session_get_rgba_size(id(s),d));
immediate!(wire_session_next_rgba(s:Buf,d:usize) => api::session_next_rgba(id(s),d));
immediate!(wire_session_is_keyboard_mode_supported(s:Buf,m:Buf) => api::session_is_keyboard_mode_supported(id(s),text(m)));
immediate!(wire_session_get_toggle_option_sync(s:Buf,k:Buf) => api::session_get_toggle_option_sync(id(s),text(k)));
wire!(wire_session_toggle_option(s:Buf,k:Buf) => api::session_toggle_option(id(s),text(k)));
wire!(wire_session_send_selected_session_id(s:Buf,v:Buf) => api::session_send_selected_session_id(id(s),text(v)));
wire!(wire_session_reconnect(s:Buf,r:bool) => api::session_reconnect(id(s),r));
wire!(wire_session_set_keyboard_mode(s:Buf,m:Buf) => api::session_set_keyboard_mode(id(s),text(m)));
wire!(wire_session_send_mouse(s:Buf,m:Buf) => api::session_send_mouse(id(s),text(m)));
wire!(wire_session_input_key(s:Buf,k:Buf,d:bool,p:bool,a:bool,c:bool,h:bool,m:bool) => api::session_input_key(id(s),text(k),d,p,a,c,h,m));
wire!(wire_session_handle_flutter_key_event(s:Buf,k:Buf,h:i32,l:i32,d:bool) => api::session_handle_flutter_key_event(id(s),text(k),h,l,d));
wire!(wire_session_input_string(s:Buf,v:Buf) => api::session_input_string(id(s),text(v)));
wire!(wire_session_ctrl_alt_del(s:Buf) => api::session_ctrl_alt_del(id(s)));
wire!(wire_session_set_image_quality(s:Buf,q:Buf) => api::session_set_image_quality(id(s),text(q)));
wire!(wire_session_set_custom_image_quality(s:Buf,q:i32) => api::session_set_custom_image_quality(id(s),q));
wire!(wire_session_set_custom_fps(s:Buf,f:i32) => api::session_set_custom_fps(id(s),f));
wire!(wire_session_read_remote_dir(s:Buf,p:Buf,h:bool) => api::session_read_remote_dir(id(s),text(p),h));
wire!(wire_session_create_dir(s:Buf,i:i32,p:Buf,r:bool) => api::session_create_dir(id(s),i,text(p),r));
wire!(wire_session_rename_file(s:Buf,i:i32,p:Buf,n:Buf,r:bool) => api::session_rename_file(id(s),i,text(p),text(n),r));
wire!(wire_session_remove_file(s:Buf,i:i32,p:Buf,n:i32,r:bool) => api::session_remove_file(id(s),i,text(p),n,r));
wire!(wire_session_remove_all_empty_dirs(s:Buf,i:i32,p:Buf,r:bool) => api::session_remove_all_empty_dirs(id(s),i,text(p),r));
wire!(wire_session_send_files(s:Buf,i:i32,p:Buf,t:Buf,n:i32,h:bool,r:bool,d:bool) => api::session_send_files(id(s),i,text(p),text(t),n,h,r,d));
wire!(wire_session_cancel_job(s:Buf,i:i32) => api::session_cancel_job(id(s),i));
