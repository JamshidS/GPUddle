# Renders a frame range with the bpy module, for machines that have Blender as
# a Python package instead of a program.
# Arguments: file, output prefix, first frame, last frame, step, device
import os, sys, traceback
import bpy


def written(scene, *_):
    # C and Python buffer their output separately, so this line is the signal.
    print("GPUDDLE_FRAME %d" % scene.frame_current, flush=True)


def main():
    file, out, start, end, step, device = sys.argv[1:7]
    bpy.ops.wm.open_mainfile(filepath=file, load_ui=False, use_scripts=False)
    scene = bpy.context.scene
    scene.frame_start, scene.frame_end, scene.frame_step = int(start), int(end), int(step)
    scene.render.filepath = out
    if scene.render.engine == "CYCLES":
        prefs = bpy.context.preferences.addons["cycles"].preferences
        prefs.compute_device_type = device
        prefs.get_devices()
        for d in prefs.devices:
            d.use = d.type == device
        if not any(d.use for d in prefs.devices):
            raise RuntimeError("Blender found no %s GPU" % device)
        scene.cycles.device = "GPU"
    bpy.app.handlers.render_write.append(written)
    bpy.ops.render.render(animation=True)


code = 1
try:
    main()
    code = 0
except BaseException:
    traceback.print_exc()
# A normal exit can hang in the bpy module after an error.
sys.stdout.flush()
sys.stderr.flush()
os._exit(code)
